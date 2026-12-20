package v1

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"net/http"
	"strconv"
	"time"
	"unicode"

	"markpost/internal/apierr"
	"markpost/internal/domain/audit"
	"markpost/internal/domain/post"
	"markpost/internal/domain/user"
	"markpost/internal/service"
	postsvc "markpost/internal/service/post"
	"markpost/internal/web"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
)

// PostService defines the interface for post-related operations.
type PostService interface {
	CreatePost(ctx context.Context, title, body string, userID int) (string, error)
	CreateEmailPost(ctx context.Context, raw []byte, notifyType post.NotifyType, userID int) (string, error)
	RenderPost(ctx context.Context, qid string) (postsvc.RenderedPost, error)
	GetPostSource(ctx context.Context, qid string) (postsvc.PostSource, error)
	GetUserPosts(ctx context.Context, userID int, search string, offset, limit int) ([]post.Post, int64, error)
	DeletePostByQID(ctx context.Context, qid string, ownerID int) error
}

// errKindNotAPostKind is the validation error for a kind that names no post kind.
var errKindNotAPostKind = service.NewValidation([]service.FieldDetail{
	{Field: "kind", Code: service.ErrOneOf, Param: "markdown email"},
})

// CreatePost godoc
// @Summary Create a new post with a post key
// @Description A request without a kind, or with kind "markdown", creates a post from a title and a markdown body. With kind "email" it creates one from an RFC 5322 message, and the response is the new post's QID in both cases.
// @Tags posts
// @Accept json
// @Produce json
// @Param post_key path string true "Post key used for authentication"
// @Param body body CreatePostBody true "The post to create, in the shape of its kind"
// @Success 201 {object} CreatePostResponse
// @Failure 400 {object} apierr.ErrorResponse
// @Failure 401 {object} apierr.ErrorResponse
// @Router /{post_key} [post]
func CreatePost(postSvc PostService) gin.HandlerFunc {
	return func(c *gin.Context) {
		withUser(c, func(u *user.User) {
			// The kind decides which type the body is bound as, so it is read
			// first, from the bytes both bindings share. A body that carries no
			// kind — or that does not parse at all, which is not the probe's to
			// report — is a markdown post, bound and reported exactly as it was
			// before kinds existed.
			var probe PostKindProbe
			if err := c.ShouldBindBodyWith(&probe, binding.JSON); err == nil && len(probe.Kind) > 0 {
				kind, known := postKind(probe.Kind)
				if !known {
					apierr.RespondError(c, errKindNotAPostKind)
					return
				}
				if kind == post.KindEmail {
					createEmailPost(c, postSvc, u)
					return
				}
			}

			var req PostRequest
			if !bindJSONBody(c, &req) {
				return
			}

			id, err := postSvc.CreatePost(c.Request.Context(), req.Title, req.Body, u.ID)
			if err != nil {
				apierr.RespondError(c, err)
				return
			}

			c.JSON(http.StatusCreated, CreatePostResponse{ID: id})
		})
	}
}

// postKind reads the kind of a create request: the post kind it names, and
// whether it names one at all. A JSON null is the default kind, as an absent
// kind is.
func postKind(raw json.RawMessage) (post.Kind, bool) {
	if string(raw) == "null" {
		return post.KindMarkdown, true
	}
	var name string
	if err := json.Unmarshal(raw, &name); err != nil {
		return post.Kind(""), false
	}
	return post.ParseKind(name)
}

func createEmailPost(c *gin.Context, postSvc PostService, u *user.User) {
	var req EmailPostRequest
	if !bindJSONBody(c, &req) {
		return
	}
	// The base64 validator ran first, so this cannot fail.
	raw, _ := base64.StdEncoding.DecodeString(req.Raw)

	id, err := postSvc.CreateEmailPost(c.Request.Context(), raw, post.ParseNotifyType(req.NotifyType), u.ID)
	if err != nil {
		apierr.RespondError(c, err)
		return
	}
	c.JSON(http.StatusCreated, CreatePostResponse{ID: id})
}

// postPageCSP is the second defense layer for the server-rendered post page:
// the shell loads a single self-hosted stylesheet and renders sanitized,
// script-free HTML (bluemonday allowlist is the first layer), so everything
// else is denied. Post bodies embed external images, hence img-src.
const postPageCSP = "default-src 'none'; style-src 'self'; img-src https:; base-uri 'none'; form-action 'none'"

// emailPageCSP is the policy of an email post's page. On top of the markdown
// page's it admits what the message needs: the document in the frame is a
// srcdoc, so it inherits this policy and brings its own inline styles and
// data-URI images, and the one self-hosted script sizes the frame. The frame
// is sandboxed without scripts and its document carries a tighter policy still.
const emailPageCSP = "default-src 'none'; style-src 'self' 'unsafe-inline'; script-src 'self'; " +
	"img-src https: data:; base-uri 'none'; form-action 'none'"

// setNotFoundCacheHeader makes a post lookup's 404 edge-cacheable for 60s
// (specs/backend/caching.md): QID-enumeration probes are then
// absorbed by the CDN instead of re-originating on every request. Only the
// not-found case is marked — other errors stay uncacheable.
func setNotFoundCacheHeader(c *gin.Context, err error) {
	if se, ok := service.AsError(err); ok && se.Code == service.ErrNotFound {
		c.Header("Cache-Control", "public, max-age=60, s-maxage=60")
	}
}

// RenderPost godoc
// @Summary Render a post as HTML, or return its source
// @Description Without a format, the post's public page. With format=raw, the source: the markdown of a markdown post, or the original message of an email post as a message/rfc822 attachment.
// @Tags posts
// @Produce html
// @Param id path string true "Post QID"
// @Param format query string false "Response format (raw returns the post's source)"
// @Success 200 {string} string ""
// @Failure 404 {object} apierr.ErrorResponse
// @Router /{id} [get]
func RenderPost(postSvc PostService) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		isRaw := c.Query("format") == "raw"

		setCacheHeaders := func(etag string, createdAt time.Time) {
			c.Header("ETag", `"`+etag+`"`)
			c.Header("Cache-Control", "public, max-age=300, s-maxage=3600")
			c.Header("Cache-Tag", "post-"+id)
			c.Header("Vary", "Accept-Encoding")
			if !createdAt.IsZero() {
				c.Header("Last-Modified", createdAt.UTC().Format(http.TimeFormat))
			}
		}

		if isRaw {
			src, err := postSvc.GetPostSource(c.Request.Context(), id)
			if err != nil {
				setNotFoundCacheHeader(c, err)
				apierr.RespondError(c, err)
				return
			}
			setCacheHeaders(src.ETag, src.CreatedAt)
			if etagMatch(c.GetHeader("If-None-Match"), src.ETag) {
				c.AbortWithStatus(http.StatusNotModified)
				return
			}
			if src.Kind == post.KindEmail {
				c.Header("Content-Disposition", `attachment; filename="`+id+`.eml"`)
				c.Data(http.StatusOK, "message/rfc822", []byte(src.Body))
				return
			}
			c.Data(http.StatusOK, "text/markdown; charset=utf-8", []byte("# "+src.Title+"\n\n"+src.Body))
			return
		}

		page, err := postSvc.RenderPost(c.Request.Context(), id)
		if err != nil {
			setNotFoundCacheHeader(c, err)
			apierr.RespondError(c, err)
			return
		}
		setCacheHeaders(page.ETag, page.CreatedAt)
		if etagMatch(c.GetHeader("If-None-Match"), page.ETag) {
			c.AbortWithStatus(http.StatusNotModified)
			return
		}
		if page.Kind == post.KindEmail {
			c.Header("Content-Security-Policy", emailPageCSP)
			c.HTML(http.StatusOK, "email.html", newEmailPage(id, page))
			return
		}
		c.Header("Content-Security-Policy", postPageCSP)
		c.HTML(http.StatusOK, "post.html", gin.H{
			"Title":   page.Title,
			"Body":    template.HTML(page.HTML),
			"CSSHash": web.CSSHash,
		})
	}
}

// emailPage is the data of an email post's page.
type emailPage struct {
	QID           string
	Subject       string
	Avatar        string
	SenderName    string
	SenderAddress string
	FromDisplay   string
	ToAddrs       string
	ToDisplay     string
	CcAddrs       string
	SentAtISO     string
	SentAtText    string
	MessageID     string
	// Document is the frame's srcdoc. The template escapes it.
	Document    string
	Attachments []emailAttachment
	CSSHash     string
	JSHash      string
}

// emailAttachment is an attachment listed under an email's body. It is listed,
// not served: the original message below the list carries it.
type emailAttachment struct {
	Name     string
	SizeText string
}

func newEmailPage(qid string, page postsvc.RenderedPost) emailPage {
	e := page.Email
	sentAt := page.CreatedAt
	if e.SentAt != nil {
		sentAt = *e.SentAt
	}
	attachments := make([]emailAttachment, 0, len(e.Attachments))
	for _, a := range e.Attachments {
		name := a.Name
		if name == "" {
			name = "(unnamed)"
		}
		attachments = append(attachments, emailAttachment{Name: name, SizeText: formatByteSize(a.Size)})
	}
	// The sender is shown by name where there is one, by address otherwise,
	// and the address under the name only beside a name.
	senderName, senderAddress := e.FromName, e.FromAddress
	if senderName == "" {
		senderName = senderAddress
	}
	if senderName == senderAddress {
		senderAddress = ""
	}
	fromDisplay := e.FromAddress
	if e.FromName != "" {
		fromDisplay = e.FromName
		if e.FromAddress != "" {
			fromDisplay += " <" + e.FromAddress + ">"
		}
	}
	if fromDisplay == "" {
		fromDisplay, senderName = "(no sender)", "(no sender)"
	}
	toDisplay := e.ToAddrs
	if toDisplay == "" {
		toDisplay = "(undisclosed recipients)"
	}
	return emailPage{
		QID:           qid,
		Subject:       e.Subject,
		Avatar:        avatarLetter(e.FromName, e.FromAddress),
		SenderName:    senderName,
		SenderAddress: senderAddress,
		FromDisplay:   fromDisplay,
		ToAddrs:       e.ToAddrs,
		ToDisplay:     toDisplay,
		CcAddrs:       e.CcAddrs,
		SentAtISO:     sentAt.UTC().Format(time.RFC3339),
		SentAtText:    sentAt.Format("2006-01-02 15:04:05 -07:00"),
		MessageID:     e.MessageID,
		Document:      e.Document,
		Attachments:   attachments,
		CSSHash:       web.CSSHash,
		JSHash:        web.JSHash,
	}
}

// avatarLetter is the sender's avatar: the initial of its display name, or of
// its address where there is no name.
func avatarLetter(name, address string) string {
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return string(unicode.ToUpper(r))
		}
	}
	for _, r := range address {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return string(unicode.ToUpper(r))
		}
	}
	return "?"
}

// formatByteSize renders a size in bytes at the unit that keeps it under 1000.
func formatByteSize(n int) string {
	switch {
	case n < 1000:
		return strconv.Itoa(n) + " B"
	case n < 1000*1000:
		return strconv.FormatInt(int64(n)/1000, 10) + " KB"
	case n < 1000*1000*1000:
		return strconv.FormatInt(int64(n)/(1000*1000), 10) + " MB"
	default:
		return strconv.FormatInt(int64(n)/(1000*1000*1000), 10) + " GB"
	}
}

// PostsList godoc
// @Summary List the current user's posts
// @Tags posts
// @Produce json
// @Security BearerAuth
// @Param search query string false "Title/body search (B3.3)"
// @Param page query int false "Page number (min 1)" default(1)
// @Param limit query int false "Items per page (min 1)" default(20)
// @Success 200 {object} PostsListResponse
// @Failure 401 {object} apierr.ErrorResponse
// @Router /api/v1/posts [get]
func PostsList(postSvc PostService) gin.HandlerFunc {
	return func(c *gin.Context) {
		var q PostsQuery
		if err := c.ShouldBindQuery(&q); err != nil {
			writeBindingError(c, &q, err)
			return
		}
		if !validatePaginationQuery(c, &q.PaginationQuery) {
			return
		}
		u, ok := requireUser(c)
		if !ok {
			return
		}
		items, total, err := postSvc.GetUserPosts(c.Request.Context(), u.ID, q.Search, q.Offset, q.Limit)
		if err != nil {
			apierr.RespondError(c, err)
			return
		}
		writePaginatedList(c, items, total, q.PaginationQuery, newPostListItem, paginatedWrap[PostListItem]("posts"))
	}
}

// DeleteOwnPost godoc
// @Summary Delete a post owned by the current user
// @Tags posts
// @Produce json
// @Security BearerAuth
// @Param id path string true "Post QID"
// @Success 204 {string} string ""
// @Failure 401 {object} apierr.ErrorResponse
// @Failure 404 {object} apierr.ErrorResponse
// @Router /api/v1/posts/{id} [delete]
func DeleteOwnPost(postSvc PostService) gin.HandlerFunc {
	return func(c *gin.Context) {
		withUser(c, func(u *user.User) {
			qid := c.Param("id")
			if err := postSvc.DeletePostByQID(c.Request.Context(), qid, u.ID); err != nil {
				apierr.RespondError(c, err)
				return
			}
			c.Status(http.StatusNoContent)
		})
	}
}

// DeleteAnyPost godoc
// @Summary Delete any post (admin)
// @Tags admin
// @Produce json
// @Security BearerAuth
// @Param id path string true "Post QID"
// @Success 204 {string} string ""
// @Failure 401 {object} apierr.ErrorResponse
// @Failure 404 {object} apierr.ErrorResponse
// @Router /api/v1/admin/posts/{id} [delete]
func DeleteAnyPost(postSvc PostService, auditSvc AuditRecorderPort) gin.HandlerFunc {
	return func(c *gin.Context) {
		qid := c.Param("id")
		if err := postSvc.DeletePostByQID(c.Request.Context(), qid, 0); err != nil {
			apierr.RespondError(c, err)
			return
		}

		// C3.2 漏洞补正：admin 删帖补审计（原 handler 无 RecordAudit）。
		if auditSvc != nil {
			_ = auditSvc.RecordAudit(c.Request.Context(), audit.Entry{
				ActorID:    currentUserID(c),
				Action:     "post.delete",
				TargetType: "post",
				TargetID:   qid,
				IP:         c.ClientIP(),
			})
		}
		c.Status(http.StatusNoContent)
	}
}

// AuditRecorderPort is the minimal audit-recording dependency used by
// DeleteAnyPost (C3.2).
type AuditRecorderPort interface {
	RecordAudit(ctx context.Context, e audit.Entry) error
}
