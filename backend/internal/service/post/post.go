// Package post provides post-related business logic and services.
package post

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"markpost/internal/config"
	"markpost/internal/domain/post"
	"markpost/internal/service"

	"github.com/cespare/xxhash/v2"
	"github.com/microcosm-cc/bluemonday"
	"github.com/tdewolff/minify/v2"
	minhtml "github.com/tdewolff/minify/v2/html"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"
	"golang.org/x/sync/singleflight"
)

// Metrics is the subset of the observability instruments the post service and
// its CDN purger record. Implementations are typically *observability.Metrics;
// a nil value (noopMetrics) makes metrics opt-in so existing callers and tests
// are unchanged.
type Metrics interface {
	IncPostsCreated(ctx context.Context)
	IncRenderCacheHit(ctx context.Context)
	IncRenderCacheMiss(ctx context.Context)
	IncCDNPurgeSuccess(ctx context.Context)
	IncCDNPurgeFailure(ctx context.Context)
	IncCDNPurgeSkipped(ctx context.Context)
}

type noopMetrics struct{}

func (noopMetrics) IncPostsCreated(context.Context)    {}
func (noopMetrics) IncRenderCacheHit(context.Context)  {}
func (noopMetrics) IncRenderCacheMiss(context.Context) {}
func (noopMetrics) IncCDNPurgeSuccess(context.Context) {}
func (noopMetrics) IncCDNPurgeFailure(context.Context) {}
func (noopMetrics) IncCDNPurgeSkipped(context.Context) {}

// Service provides post-related business logic.
type Service struct {
	postRepo       post.Repository
	emailRepo      post.EmailRepository
	md             goldmark.Markdown
	sanitizer      *bluemonday.Policy
	emailSanitizer *bluemonday.Policy
	minifier       *minify.M
	delivery       post.DeliveryEnqueuer
	cache          renderCache
	group          singleflight.Group
	purger         Purger
	metrics        Metrics
	loggerVal      *slog.Logger
}

// Option configures a Service.
type Option func(*Service)

// WithMetrics injects the business-metrics recorder. Without it the service
// runs with a no-op recorder.
func WithMetrics(m Metrics) Option {
	return func(s *Service) {
		if m != nil {
			s.metrics = m
		}
	}
}

// WithLogger injects a structured logger for key business events (post
// create/read). Without it the service uses slog.Default(), so logs always
// carry trace_id via the installed trace handler.
func WithLogger(l *slog.Logger) Option {
	return func(s *Service) {
		if l != nil {
			s.loggerVal = l
		}
	}
}

// WithEmailRepository injects the store of email posts. Without it the service
// can neither create nor render email posts.
func WithEmailRepository(repo post.EmailRepository) Option {
	return func(s *Service) {
		s.emailRepo = repo
	}
}

// NewService creates a new Service instance. The in-process render cache
// (singleflight + ristretto) is built from the [render] config section; when
// disabled the service behaves exactly as it did before caching.
func NewService(postRepo post.Repository, delivery post.DeliveryEnqueuer, opts ...Option) *Service {
	s := &Service{
		postRepo:       postRepo,
		md:             newGoldmark(),
		sanitizer:      newPostHTMLSanitizer(),
		emailSanitizer: newEmailHTMLSanitizer(),
		minifier:       newHTMLMinifier(),
		delivery:       delivery,
		cache:          newRenderCache(),
		metrics:        noopMetrics{},
		loggerVal:      slog.Default(),
	}
	for _, opt := range opts {
		opt(s)
	}
	// The purger records its outcome counters through the same recorder as the
	// service, so it must be built after the options have injected the metrics.
	s.purger = newPurger(s.metrics)
	return s
}

func newGoldmark() goldmark.Markdown {
	return goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(
			// Replace the default emphasis parser with a CJK-aware one so that
			// ** adjacent to CJK fullwidth punctuation (e.g. （注）**后) closes
			// normally instead of mis-pairing. goldmark (v1.7.13) sorts inline
			// parsers by priority ASCENDING and consults them first-match-wins,
			// so the replacement must sit BELOW the default emphasis parser's
			// 500 to shadow it — at any higher value it would never run.
			parser.WithInlineParsers(
				util.Prioritized(&cjkEmphasisParser{}, 400),
			),
		),
		goldmark.WithRendererOptions(
			html.WithUnsafe(),
			html.WithHardWraps(),
		),
	)
}

func newHTMLMinifier() *minify.M {
	m := minify.New()
	m.AddFunc("text/html", minhtml.Minify)
	return m
}

// newRenderCache builds the render cache from config. A failure to construct
// ristretto is logged and degrades to a no-op cache rather than aborting
// startup, so a misconfigured cache never takes the read path down.
func newRenderCache() renderCache {
	cfg := config.Get().Render
	if !cfg.Enabled {
		return noopCache{}
	}
	maxCost := int64(cfg.CacheSizeBytes)
	if maxCost <= 0 {
		return noopCache{}
	}
	c, err := newRistrettoCache(maxCost, int64(cfg.NumCounters), int64(cfg.BufferItems))
	if err != nil {
		log.Printf("post: render cache disabled (ristretto init failed: %v)", err)
		return noopCache{}
	}
	return c
}

// newPostHTMLSanitizer builds the HTML allowlist applied to every rendered post.
// UGCPolicy already permits GFM tables, <details>/<summary>, <del>, links and
// images while stripping <script>/<iframe>, event handlers and non-http(s)
// URL schemes. On top of it we allow the GFM tasklist checkbox and harden
// external links against tabnabbing.
func newPostHTMLSanitizer() *bluemonday.Policy {
	return bluemonday.UGCPolicy().
		AllowAttrs("type").Matching(regexp.MustCompile(`^checkbox$`)).OnElements("input").
		AllowAttrs("checked", "disabled").OnElements("input").
		AddTargetBlankToFullyQualifiedLinks(true).
		RequireNoReferrerOnFullyQualifiedLinks(true)
}

// rawHTMLElementRe matches HTML elements parsed in raw-text / RCDATA mode.
// An unterminated one — e.g. a literal "<script>" that appears in post prose —
// makes the HTML tokenizer swallow the rest of the document as element text,
// hiding every following block (this is exactly the post1 bug, and it fools
// bluemonday the same way it fools a browser). Escaping only the opening "<"
// renders such tags as inert visible text before sanitization, so the page can
// no longer be truncated and the sanitizer keeps full control.
var rawHTMLElementRe = regexp.MustCompile(
	`(?i)<(/?)(script|style|iframe|noscript|noframes|noembed|textarea|title|xmp|plaintext)([\s/>])`,
)

func neutralizeRawHTMLElements(htmlContent string) string {
	return rawHTMLElementRe.ReplaceAllString(htmlContent, "&lt;$1$2$3")
}

// imgTagRe matches every <img> open tag in sanitized output (bluemonday
// re-serializes tag names in lowercase, so the case-insensitive flag is a
// no-cost guard).
var imgTagRe = regexp.MustCompile(`(?i)<img\b`)

// addNoReferrerToImages stamps referrerpolicy="no-referrer" onto every rendered
// <img>. Image hosts commonly run Referer allow-lists (anti-hotlinking) that
// 403 cross-site referrals, so post-embedded images from such hosts only load
// when no Referer is sent. External <a> links are already covered by the
// sanitizer's RequireNoReferrerOnFullyQualifiedLinks. Applied after
// sanitization: the policy strips any source-supplied referrerpolicy (not on
// the allowlist), so injection can never produce a duplicate attribute.
func addNoReferrerToImages(htmlContent string) string {
	return imgTagRe.ReplaceAllString(htmlContent, `<img referrerpolicy="no-referrer"`)
}

// logger returns the service logger, defaulting to slog.Default() when the
// field is nil (e.g. tests that build a Service struct literal directly).
func (s *Service) logger() *slog.Logger {
	if s.loggerVal == nil {
		return slog.Default()
	}
	return s.loggerVal
}

// recorder returns the injected metrics, defaulting to the no-op recorder when
// unset (e.g. tests that build a Service struct literal directly), so the
// instrumented render paths never nil-deref.
func (s *Service) recorder() Metrics {
	if s.metrics == nil {
		return noopMetrics{}
	}
	return s.metrics
}

func (s *Service) getPostByQID(ctx context.Context, qid string) (*post.Post, error) {
	p, err := s.postRepo.GetByQID(ctx, qid)
	if err != nil {
		return nil, service.WrapNotFoundOrInternal(err, "post not found", "get post failed")
	}
	return p, nil
}

// CreatePost creates a new post and enqueues it for delivery.
func (s *Service) CreatePost(ctx context.Context, title, body string, userID int) (string, error) {
	p, err := s.postRepo.Create(ctx, title, body, userID)
	if err != nil {
		return "", service.Wrap(service.ErrInternal, "create post failed", err)
	}
	s.announceCreated(ctx, p)

	return p.QID, nil
}

// announceCreated records a freshly created post and enqueues it for delivery.
func (s *Service) announceCreated(ctx context.Context, p *post.Post) {
	s.metrics.IncPostsCreated(ctx)
	s.logger().InfoContext(ctx, "post created",
		"qid", p.QID,
		"post_id", p.ID,
		"kind", p.Kind,
		"user_id", p.UserID,
		"created_at_unix", p.CreatedAt.Unix(),
		"created_at_iso", p.CreatedAt.UTC().Format(time.RFC3339Nano),
	)

	if s.delivery != nil {
		s.delivery.Enqueue(ctx, post.DeliveryJob{
			UserID:  p.UserID,
			PostID:  p.ID,
			PostQID: p.QID,
			Title:   p.Title,
			Body:    p.Body,
		})
	}
}

// RenderedPost is a rendered post page, for either post kind. A markdown post
// carries its sanitized body in HTML; an email post carries the header fields
// and the frame document in Email.
type RenderedPost struct {
	Kind      post.Kind
	Title     string
	HTML      string
	Email     *RenderedEmail
	ETag      string
	CreatedAt time.Time
}

// RenderPost renders a post's page for either post kind and returns it with
// the kind it was rendered as.
func (s *Service) RenderPost(ctx context.Context, qid string) (RenderedPost, error) {
	v, err := s.renderPostHTML(ctx, qid)
	if err != nil {
		return RenderedPost{}, err
	}
	return RenderedPost{
		Kind:      v.kind,
		Title:     v.title,
		HTML:      v.body,
		Email:     v.email,
		ETag:      v.etag,
		CreatedAt: v.createdAt,
	}, nil
}

// RenderPostHTML renders a post's body as sanitized, minified HTML and returns
// the title, the rendered HTML, the response ETag (xxhash64 of the rendered
// output), and the post's creation time (for Last-Modified) for
// conditional-GET revalidation. The DB read + render pipeline runs behind a
// ristretto cache fronted by singleflight: a cache hit skips goldmark/bluemonday
// entirely, and concurrent misses for the same QID collapse to one render.
// For an email post the HTML is the frame document of RenderPost.
func (s *Service) RenderPostHTML(ctx context.Context, qid string) (title, html, etag string, createdAt time.Time, err error) {
	v, err := s.renderPostHTML(ctx, qid)
	if err != nil {
		return "", "", "", time.Time{}, err
	}
	return v.title, v.body, v.etag, v.createdAt, nil
}

func (s *Service) renderPostHTML(ctx context.Context, qid string) (renderResult, error) {
	key := cacheKey(qid, "html")

	// Counted at the request decision point, not inside the cache
	// implementation: the singleflight re-check performs a second Get on every
	// cold miss and would inflate the miss count (MRFC
	// 2026-09-03-cache-purge-observability). A miss means "entered the
	// singleflight path", even when the rare re-check race later finds the
	// leader's entry.
	if v, ok := s.cache.Get(key); ok {
		s.recorder().IncRenderCacheHit(ctx)
		return v, nil
	}
	s.recorder().IncRenderCacheMiss(ctx)

	v, err, _ := s.group.Do(key, func() (any, error) {
		if cached, ok := s.cache.Get(key); ok {
			return cached, nil
		}
		// Every follower of this singleflight result inherits the first
		// caller's ctx: if that one request disconnects mid-fetch, the DB read
		// would fail for all waiters at once. Detach from the request's
		// cancellation while keeping its values (trace ids) — the same pattern
		// as the CDN purge path in DeletePostByQID.
		fetchCtx := context.WithoutCancel(ctx)
		p, err := s.getPostByQID(fetchCtx, qid)
		if err != nil {
			return nil, err
		}
		if p.Kind == post.KindEmail {
			result, err := s.renderEmailResult(fetchCtx, p)
			if err != nil {
				return nil, err
			}
			s.cache.Set(key, result, int64(len(result.body)))
			return result, nil
		}
		s.logger().DebugContext(fetchCtx, "render post html",
			"qid", qid,
			"post_id", p.ID,
			"created_at_iso", p.CreatedAt.UTC().Format(time.RFC3339Nano),
		)
		var buf bytes.Buffer
		if err := s.md.Convert([]byte(p.Body), &buf); err != nil {
			return nil, service.Wrap(service.ErrInternal, "render post failed", err)
		}
		sanitized := s.sanitizer.Sanitize(neutralizeRawHTMLElements(buf.String()))
		minified, mErr := s.minifyHTML(addNoReferrerToImages(sanitized))
		if mErr != nil {
			return nil, service.Wrap(service.ErrInternal, "render post failed", mErr)
		}
		result := renderResult{
			title:     p.Title,
			body:      minified,
			etag:      etagHex(minified),
			createdAt: p.CreatedAt,
			kind:      post.KindMarkdown,
		}
		s.cache.Set(key, result, int64(len(minified)))
		return result, nil
	})
	if err != nil {
		return renderResult{}, err
	}
	r, ok := v.(renderResult)
	if !ok {
		return renderResult{}, service.New(service.ErrInternal, "render post failed")
	}
	return r, nil
}

// renderEmailResult renders an email post's page data. The ETag covers every
// field the page shows, not only the document.
func (s *Service) renderEmailResult(ctx context.Context, p *post.Post) (renderResult, error) {
	if s.emailRepo == nil {
		return renderResult{}, service.Wrap(service.ErrInternal, "render post failed", errEmailPostsUnavailable)
	}
	e, err := s.emailRepo.GetEmailByPostID(ctx, p.ID)
	if err != nil {
		return renderResult{}, service.Wrap(service.ErrInternal, "render email post failed", err)
	}
	r, err := s.renderEmail(e)
	if err != nil {
		return renderResult{}, service.Wrap(service.ErrInternal, "render email post failed", err)
	}
	encoded, err := json.Marshal(r)
	if err != nil {
		return renderResult{}, service.Wrap(service.ErrInternal, "render email post failed", err)
	}
	result := renderResult{
		title:     p.Title,
		body:      r.Document,
		etag:      etagHex(string(encoded)),
		createdAt: p.CreatedAt,
		kind:      post.KindEmail,
		email:     r,
	}
	return result, nil
}

// PostSource is a post's raw source, for either post kind: the markdown
// document of a markdown post (the body as submitted), or the original RFC
// 5322 message of an email post.
type PostSource struct {
	Kind      post.Kind
	Title     string
	Body      string
	ETag      string
	CreatedAt time.Time
}

// GetPostSource returns a post's raw source with the kind it was read as.
func (s *Service) GetPostSource(ctx context.Context, qid string) (PostSource, error) {
	v, err := s.postSource(ctx, qid)
	if err != nil {
		return PostSource{}, err
	}
	return PostSource{Kind: v.kind, Title: v.title, Body: v.body, ETag: v.etag, CreatedAt: v.createdAt}, nil
}

// GetPostMarkdown retrieves a post's raw markdown content and returns the
// title, the body, the response ETag (xxhash64 of the raw response body
// "# <title>\n\n<body>", matching what the handler serves), and the post's
// creation time (for Last-Modified). Like RenderPostHTML it is cache-fronted
// and singleflight-guarded, but its "render" is plain string concatenation
// (no goldmark/bluemonday), so the miss path is cheap.
func (s *Service) GetPostMarkdown(ctx context.Context, qid string) (title, body, etag string, createdAt time.Time, err error) {
	v, err := s.postSource(ctx, qid)
	if err != nil {
		return "", "", "", time.Time{}, err
	}
	return v.title, v.body, v.etag, v.createdAt, nil
}

func (s *Service) postSource(ctx context.Context, qid string) (renderResult, error) {
	key := cacheKey(qid, "raw")

	// Same accounting contract as RenderPostHTML; both variants share the
	// counters (no variant attribute).
	if v, ok := s.cache.Get(key); ok {
		s.recorder().IncRenderCacheHit(ctx)
		return v, nil
	}
	s.recorder().IncRenderCacheMiss(ctx)

	v, err, _ := s.group.Do(key, func() (any, error) {
		if cached, ok := s.cache.Get(key); ok {
			return cached, nil
		}
		// See RenderPostHTML: the shared fetch must not follow the first
		// caller's request lifecycle.
		fetchCtx := context.WithoutCancel(ctx)
		p, err := s.getPostByQID(fetchCtx, qid)
		if err != nil {
			return nil, err
		}
		if p.Kind == post.KindEmail {
			if s.emailRepo == nil {
				return nil, service.Wrap(service.ErrInternal, "read post source failed", errEmailPostsUnavailable)
			}
			e, err := s.emailRepo.GetEmailByPostID(fetchCtx, p.ID)
			if err != nil {
				return nil, service.Wrap(service.ErrInternal, "read email post source failed", err)
			}
			raw := string(e.RawMIME)
			result := renderResult{title: p.Title, body: raw, etag: etagHex(raw), createdAt: p.CreatedAt, kind: post.KindEmail}
			s.cache.Set(key, result, int64(len(raw)))
			return result, nil
		}
		rawBody := "# " + p.Title + "\n\n" + p.Body
		result := renderResult{
			title:     p.Title,
			body:      p.Body,
			etag:      etagHex(rawBody),
			createdAt: p.CreatedAt,
			kind:      post.KindMarkdown,
		}
		s.cache.Set(key, result, int64(len(rawBody)))
		return result, nil
	})
	if err != nil {
		return renderResult{}, err
	}
	r, ok := v.(renderResult)
	if !ok {
		return renderResult{}, service.New(service.ErrInternal, "render post failed")
	}
	return r, nil
}

func (s *Service) minifyHTML(htmlContent string) (string, error) {
	var buf bytes.Buffer
	if err := s.minifier.Minify("text/html", &buf, strings.NewReader(htmlContent)); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func etagHex(s string) string {
	return fmt.Sprintf("%016x", xxhash.Sum64String(s))
}

// GetUserPosts retrieves posts for a specific user with pagination and an
// optional title/body search (B3.3/F.5).
func (s *Service) GetUserPosts(ctx context.Context, userID int, search string, offset, limit int) ([]post.Post, int64, error) {
	return service.Paginate(
		func() ([]post.Post, error) { return s.postRepo.GetByUserID(ctx, userID, search, offset, limit) },
		func() (int64, error) { return s.postRepo.CountByUserIDSearch(ctx, userID, search) },
		"user posts",
	)
}

// GetAllPosts retrieves all posts with optional search + username filter
// (admin; F.9).
func (s *Service) GetAllPosts(ctx context.Context, search, username string, offset, limit int) ([]post.Post, int64, error) {
	return service.Paginate(
		func() ([]post.Post, error) { return s.postRepo.ListAll(ctx, search, username, offset, limit) },
		func() (int64, error) { return s.postRepo.CountAll(ctx, search, username) },
		"all posts",
	)
}

// CountAllPosts returns the total post count (admin stats, D2.4).
func (s *Service) CountAllPosts(ctx context.Context) (int64, error) {
	return s.postRepo.CountAll(ctx, "", "")
}

// CountSince counts posts created at or after since (admin stats delta, D2.4).
func (s *Service) CountSince(ctx context.Context, since time.Time) (int64, error) {
	return s.postRepo.CountSince(ctx, since)
}

// DeletePost deletes a post by its ID. Prefer DeletePostByQID for the active
// deletion path, which also invalidates the render cache and issues a CDN purge.
func (s *Service) DeletePost(ctx context.Context, id int) error {
	_, err := s.postRepo.DeleteByID(ctx, id)
	return service.WrapNotFoundOrInternal(err, "post not found", "delete post failed")
}

// DeletePostByQID deletes a post by QID, scoped to ownerID when non-zero
// (JWT owner path). An ownerID of 0 deletes without an owner constraint
// (admin path). It removes the DB row, drops both render-cache variants
// synchronously, and enqueues a best-effort CDN cache-tag purge
// asynchronously. A failed purge is logged and swallowed; the CDN falls back to
// its natural TTL. Returns ErrNotFound when no row matched (wrong QID, or the
// post belongs to a different owner).
func (s *Service) DeletePostByQID(ctx context.Context, qid string, ownerID int) error {
	affected, err := s.postRepo.DeleteByQID(ctx, qid, ownerID)
	if err != nil {
		return service.WrapNotFoundOrInternal(err, "post not found", "delete post failed")
	}
	if affected == 0 {
		return service.New(service.ErrNotFound, "post not found")
	}

	s.invalidateCache(qid)

	// The purge is best-effort and must outlive the request: WithoutCancel
	// inherits ctx values but detaches from the request's cancellation, then
	// WithTimeout bounds the purge itself.
	purgeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	go func() {
		defer cancel()
		s.purger.PurgePost(purgeCtx, qid)
	}()

	return nil
}

// invalidateCache removes both render-cache variants for a QID. Called
// synchronously on every deletion path (user delete, admin delete, prune).
func (s *Service) invalidateCache(qid string) {
	s.cache.Delete(cacheKey(qid, "html"))
	s.cache.Delete(cacheKey(qid, "raw"))
}

// PruneExpired deletes expired posts based on retention days. It removes the
// DB rows and origin render-cache entries but does NOT issue CDN purges —
// stale delivery of already-expired ephemeral content is harmless and the prune
// volume could be large.
func (s *Service) PruneExpired(ctx context.Context, retentionDays, batchSize int) error {
	if retentionDays <= 0 {
		return service.New(service.ErrValidation, "retention days must be positive")
	}
	if batchSize <= 0 {
		batchSize = 99
	}

	qids, err := s.postRepo.PruneExpired(ctx, retentionDays, batchSize)
	if err != nil {
		return service.Wrap(service.ErrInternal, "prune expired posts failed", err)
	}

	for _, qid := range qids {
		s.invalidateCache(qid)
	}

	return nil
}

// CountExpired counts expired posts based on retention days.
func (s *Service) CountExpired(ctx context.Context, retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		return 0, service.New(service.ErrValidation, "retention days must be positive")
	}

	count, err := s.postRepo.CountExpired(ctx, retentionDays)
	if err != nil {
		return 0, service.Wrap(service.ErrInternal, "count expired posts failed", err)
	}

	return count, nil
}
