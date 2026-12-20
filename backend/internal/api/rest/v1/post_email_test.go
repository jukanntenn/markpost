package v1

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"markpost/internal/apierr"
	"markpost/internal/domain/post"
	"markpost/internal/domain/user"
	"markpost/internal/service"
	postsvc "markpost/internal/service/post"
	"markpost/internal/web"

	"github.com/gin-gonic/gin"
)

// testEmailRaw is a small RFC 5322 message in the shape machine mail takes.
const testEmailRaw = "From: Grafana <grafana-alert@example.com>\r\n" +
	"Subject: [RESOLVED] Pipeline run failed\r\n" +
	"\r\nbody\r\n"

func b64(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

type postResponse struct {
	status int
	body   string
}

func postJSON(t *testing.T, router *gin.Engine, body string) postResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/posts", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return postResponse{status: w.Code, body: w.Body.String()}
}

// legacyCreatePost is CreatePost as it was before post kinds: the whole body
// is bound as a markdown post. It is the reference a request that carries no
// kind has to be indistinguishable from.
func legacyCreatePost(postSvc PostService) gin.HandlerFunc {
	return func(c *gin.Context) {
		withUser(c, func(u *user.User) {
			var req PostRequest
			if !bindJSON(c, &req) {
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

func TestCreatePost_RequestWithoutKindIsUnchanged(t *testing.T) {
	cases := map[string]string{
		"valid":               `{"title":"T","body":"B"}`,
		"whitespace":          "\n  {\"title\": \"T\",\n \"body\": \"B\"}\n",
		"unknown field":       `{"title":"T","body":"B","source":"cron"}`,
		"missing title":       `{"body":"B"}`,
		"missing body":        `{"title":"T"}`,
		"missing both":        `{}`,
		"empty title":         `{"title":"","body":"B"}`,
		"empty body":          `{"title":"T","body":""}`,
		"null":                `null`,
		"empty":               ``,
		"not json":            `invalid`,
		"truncated json":      `{"title":"T",`,
		"title type mismatch": `{"title":123,"body":"B"}`,
		"body type mismatch":  `{"title":"T","body":[1]}`,
		"array":               `[1,2]`,
		"string":              `"str"`,
		"number":              `42`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			svc := newMockPostService()
			legacy := newTestEngine(withValidators(postValidators...))
			legacy.POST("/posts", withTestUser(1), legacyCreatePost(svc))
			current := newTestEngine(withValidators(postValidators...))
			current.POST("/posts", withTestUser(1), CreatePost(svc))

			want := postJSON(t, legacy, body)
			got := postJSON(t, current, body)
			if got.status != want.status || got.body != want.body {
				t.Errorf("status/body = %d %s, want the pre-kind %d %s", got.status, got.body, want.status, want.body)
			}
			if svc.emailArgs.raw != nil {
				t.Errorf("a request without a kind must not be created as an email post")
			}
		})
	}
}

func TestCreatePost_EmailKind(t *testing.T) {
	valid := `{"kind":"email","raw":"` + b64(testEmailRaw) + `"`
	cases := []struct {
		name   string
		body   string
		status int
		// field and code are the one field error a 422 carries.
		field, code string
	}{
		{"creates an email post", valid + `,"notify_type":"failure"}`, 201, "", ""},
		{"notify_type is optional", valid + `}`, 201, "", ""},
		{"kind markdown spelled out", `{"kind":"markdown","title":"T","body":"B"}`, 201, "", ""},
		{"null kind is the default", `{"kind":null,"title":"T","body":"B"}`, 201, "", ""},
		{"raw is required", `{"kind":"email"}`, 422, "raw", "required"},
		{"raw must be base64", `{"kind":"email","raw":"not base64!"}`, 422, "raw", "field_violation"},
		{"raw over the size limit", `{"kind":"email","raw":"` + b64(strings.Repeat("x", 2000)) + `"}`, 422, "raw", "email_too_large"},
		{"notify_type must be a notify type", valid + `,"notify_type":"critical"}`, 422, "notify_type", "not_one_of"},
		{"unknown kind", `{"kind":"postcard","title":"T","body":"B"}`, 422, "kind", "not_one_of"},
		{"non-string kind", `{"kind":123,"title":"T","body":"B"}`, 422, "kind", "not_one_of"},
		{"empty kind", `{"kind":"","title":"T","body":"B"}`, 422, "kind", "not_one_of"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newMockPostService()
			router := newTestEngine(withValidators(postValidators...))
			router.POST("/posts", withTestUser(7), CreatePost(svc))

			got := postJSON(t, router, tc.body)
			if got.status != tc.status {
				t.Fatalf("status = %d, want %d; body: %s", got.status, tc.status, got.body)
			}
			if tc.status == http.StatusCreated {
				var resp CreatePostResponse
				if err := json.Unmarshal([]byte(got.body), &resp); err != nil || resp.ID != "test-qid" {
					t.Errorf("response = %q, want the qid of the created post", got.body)
				}
				return
			}
			var resp apierr.ErrorResponse
			if err := json.Unmarshal([]byte(got.body), &resp); err != nil {
				t.Fatalf("decode error body: %v; body: %s", err, got.body)
			}
			if len(resp.Errors) != 1 || resp.Errors[0].Field != tc.field || resp.Errors[0].Code != tc.code {
				t.Errorf("errors = %+v, want one %s/%s error", resp.Errors, tc.field, tc.code)
			}
		})
	}
}

func TestCreatePost_EmailKindPassesTheDecodedMessage(t *testing.T) {
	svc := newMockPostService()
	router := newTestEngine(withValidators(postValidators...))
	router.POST("/posts", withTestUser(7), CreatePost(svc))

	got := postJSON(t, router, `{"kind":"email","raw":"`+b64(testEmailRaw)+`","notify_type":"failure"}`)
	if got.status != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body: %s", got.status, got.body)
	}
	if string(svc.emailArgs.raw) != testEmailRaw {
		t.Errorf("service got raw %q, want the decoded message", svc.emailArgs.raw)
	}
	if svc.emailArgs.notifyType != post.NotifyTypeFailure {
		t.Errorf("service got notify_type %q, want failure", svc.emailArgs.notifyType)
	}
	if p := svc.posts["test-qid"]; p == nil || p.UserID != 7 {
		t.Errorf("the post must belong to the caller")
	}
}

func TestCreatePost_EmailKindServiceError(t *testing.T) {
	errMock := &errorPostService{err: service.NewValidation([]service.FieldDetail{{Field: "raw", Code: postsvc.ErrEmailUnparseable}})}
	router := newTestEngine(withValidators(postValidators...))
	router.POST("/posts", withTestUser(7), CreatePost(errMock))

	got := postJSON(t, router, `{"kind":"email","raw":"`+b64("not a message")+`"}`)
	if got.status != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422; body: %s", got.status, got.body)
	}
}

func newEmailRenderedPost() *postsvc.RenderedEmail {
	sentAt := time.Date(2026, 12, 19, 14, 39, 50, 0, time.UTC)
	return &postsvc.RenderedEmail{
		Subject:     "[RESOLVED] Pipeline run failed",
		FromName:    "Grafana",
		FromAddress: "grafana-alert@example.com",
		ToAddrs:     "ops@example.com",
		CcAddrs:     "",
		SentAt:      &sentAt,
		MessageID:   "abc@example.com",
		Document:    `<!doctype html><html><head></head><body><p>body</p></body></html>`,
		Attachments: []postsvc.EmailAttachment{{Name: "logo.png", Size: 1234}},
	}
}

func TestRenderPost_EmailPage(t *testing.T) {
	svc := newMockPostService()
	svc.email = newEmailRenderedPost()
	_, _ = svc.CreateEmailPost(context.Background(), []byte(testEmailRaw), post.NotifyTypeInfo, 1)
	router := newTestEngine()
	router.LoadHTMLGlob("../../../../templates/*")
	router.GET("/posts/:id", RenderPost(svc))

	req := httptest.NewRequest(http.MethodGet, "/posts/test-qid", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
	if got := w.Header().Get("Content-Security-Policy"); got != emailPageCSP {
		t.Errorf("Content-Security-Policy = %q, want %q", got, emailPageCSP)
	}
	if etag := w.Header().Get("ETag"); etag != `"`+fmtEtag("email")+`"` {
		t.Errorf("ETag = %q, want the email render's", etag)
	}

	raw := w.Body.String()
	for _, want := range []string{
		`<article class="container email">`,
		`<span class="email-avatar" aria-hidden="true">G</span>`,
		`<span class="email-sender-name">Grafana</span>`,
		`<span class="email-sender-address">grafana-alert@example.com</span>`,
		`<time datetime="2026-12-19T14:39:50Z" class="email-date">2026-12-19 14:39:50 &#43;00:00</time>`,
		`<summary>to ops@example.com</summary>`,
		`<dd>Grafana &lt;grafana-alert@example.com&gt;</dd>`,
		`<dd>abc@example.com</dd>`,
		`<h1 class="post-title email-subject">[RESOLVED] Pipeline run failed</h1>`,
		`<iframe class="email-frame" title="Email content" sandbox="allow-same-origin allow-popups allow-popups-to-escape-sandbox" srcdoc="&lt;!doctype html&gt;&lt;html&gt;`,
		`<li> <span class="email-attachment-name">logo.png</span> <span class="email-attachment-size">1 KB</span> </li>`,
		`<a href="/test-qid?format=raw">Raw message (.eml)</a>`,
		`<script src="/static/email.` + web.JSHash + `.js" defer></script>`,
	} {
		if !strings.Contains(pageText(raw), want) {
			t.Errorf("page is missing %q\nbody: %s", want, raw)
		}
	}
	// The document is markup inside an attribute: escaped, never URL-encoded,
	// and never loose in the page.
	if strings.Contains(raw, "srcdoc=%3C") {
		t.Errorf("srcdoc must not be URL-encoded\nbody: %s", raw)
	}
	if strings.Contains(raw, "<p>body</p>") {
		t.Errorf("the message document must not escape into the page\nbody: %s", raw)
	}
}

var (
	anyTag     = regexp.MustCompile(`<[^>]*>`)
	whitespace = regexp.MustCompile(`\s+`)
	// Elements are laid out one per line.
	betweenTags = regexp.MustCompile(`>\s+<`)
)

// pageText removes the line breaks the template is formatted with, in a tag
// and between elements: they are layout, not content.
func pageText(page string) string {
	return betweenTags.ReplaceAllString(anyTag.ReplaceAllStringFunc(page, tagText), "> <")
}

func tagText(tag string) string {
	inner := whitespace.ReplaceAllString(strings.TrimSuffix(tag, ">"), " ")
	return strings.TrimRight(inner, " ") + ">"
}

func TestRenderPost_EmailPageNames(t *testing.T) {
	for name, tc := range map[string]struct {
		fromName, fromAddress, to string
		senderName                string
		senderAddress             bool
		from, toShown             string
	}{
		"named sender": {
			fromName: "Grafana", fromAddress: "grafana-alert@example.com", to: "ops@example.com",
			senderName: "Grafana", senderAddress: true,
			from: "Grafana &lt;grafana-alert@example.com&gt;", toShown: "ops@example.com",
		},
		"address only": {
			fromAddress: "grafana-alert@example.com", to: "ops@example.com",
			senderName: "grafana-alert@example.com",
			from:       "grafana-alert@example.com", toShown: "ops@example.com",
		},
		"name only": {
			fromName: "Grafana", to: "ops@example.com",
			senderName: "Grafana", from: "Grafana", toShown: "ops@example.com",
		},
		"no sender, no recipient": {
			senderName: "(no sender)", from: "(no sender)", toShown: "(undisclosed recipients)",
		},
	} {
		t.Run(name, func(t *testing.T) {
			svc := newMockPostService()
			svc.email = newEmailRenderedPost()
			svc.email.FromName, svc.email.FromAddress, svc.email.ToAddrs = tc.fromName, tc.fromAddress, tc.to
			svc.posts["test-qid"] = &post.Post{QID: "test-qid", Title: "Email", Kind: post.KindEmail,
				CreatedAt: time.Date(2026, 12, 19, 14, 39, 50, 0, time.UTC)}
			router := newTestEngine()
			router.LoadHTMLGlob("../../../../templates/*")
			router.GET("/posts/:id", RenderPost(svc))

			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/posts/test-qid", nil))
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body: %s", w.Code, w.Body.String())
			}

			body := pageText(w.Body.String())
			for _, want := range []string{
				`<span class="email-sender-name">` + tc.senderName + `</span>`,
				`<dd>` + tc.from + `</dd>`,
				`<summary>to ` + tc.toShown + `</summary>`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("page is missing %q\nbody: %s", want, body)
				}
			}
			if got := strings.Contains(body, `class="email-sender-address"`); got != tc.senderAddress {
				t.Errorf("page shows the sender address = %v, want %v\nbody: %s", got, tc.senderAddress, body)
			}
		})
	}
}

func TestRenderPost_EmailPageWithoutDateOrAttachments(t *testing.T) {
	svc := newMockPostService()
	svc.email = newEmailRenderedPost()
	svc.email.SentAt = nil
	svc.email.Attachments = nil
	created := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	svc.posts["test-qid"] = &post.Post{QID: "test-qid", Title: "Email", Kind: post.KindEmail, CreatedAt: created}
	router := newTestEngine()
	router.LoadHTMLGlob("../../../../templates/*")
	router.GET("/posts/:id", RenderPost(svc))

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/posts/test-qid", nil))

	body := pageText(w.Body.String())
	if !strings.Contains(body, `<time datetime="2026-12-20T08:00:00Z" class="email-date">`) {
		t.Errorf("a message without a Date falls back to the post's creation time\nbody: %s", body)
	}
	if strings.Contains(body, "email-attachments") {
		t.Errorf("no attachments, no attachment list\nbody: %s", body)
	}
}

func TestRenderPost_EmailRawIsTheMessage(t *testing.T) {
	svc := newMockPostService()
	svc.email = newEmailRenderedPost()
	_, _ = svc.CreateEmailPost(context.Background(), []byte(testEmailRaw), post.NotifyTypeInfo, 1)
	router := newTestEngine()
	router.GET("/posts/:id", RenderPost(svc))

	req := httptest.NewRequest(http.MethodGet, "/posts/test-qid?format=raw", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "message/rfc822" {
		t.Errorf("Content-Type = %q, want message/rfc822", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); cd != `attachment; filename="test-qid.eml"` {
		t.Errorf("Content-Disposition = %q, want the message as an attachment", cd)
	}
	if w.Body.String() != testEmailRaw {
		t.Errorf("body = %q, want the message exactly as it arrived", w.Body.String())
	}
}

func TestRenderPost_EmailRawConditionalGet(t *testing.T) {
	svc := newMockPostService()
	svc.email = newEmailRenderedPost()
	_, _ = svc.CreateEmailPost(context.Background(), []byte(testEmailRaw), post.NotifyTypeInfo, 1)
	router := newTestEngine()
	router.GET("/posts/:id", RenderPost(svc))

	req := httptest.NewRequest(http.MethodGet, "/posts/test-qid?format=raw", nil)
	req.Header.Set("If-None-Match", `"`+fmtEtag(testEmailRaw)+`"`)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusNotModified {
		t.Errorf("status = %d, want 304 on a matching ETag", w.Code)
	}
}

func TestPostKind(t *testing.T) {
	for raw, want := range map[string]struct {
		kind  post.Kind
		known bool
	}{
		`"markdown"`: {post.KindMarkdown, true},
		`"email"`:    {post.KindEmail, true},
		`"postcard"`: {post.Kind(""), false},
		`""`:         {post.Kind(""), false},
		`123`:        {post.Kind(""), false},
		`{"a":1}`:    {post.Kind(""), false},
		`null`:       {post.KindMarkdown, true},
	} {
		kind, known := postKind(json.RawMessage(raw))
		if kind != want.kind || known != want.known {
			t.Errorf("postKind(%s) = %q, %v; want %q, %v", raw, kind, known, want.kind, want.known)
		}
	}
}

func TestAvatarLetter(t *testing.T) {
	cases := map[[2]string]string{
		{"Grafana", "g@example.com"}:      "G",
		{"", "grafana-alert@example.com"}: "G",
		{"", ""}:                          "?",
		{"-- x", ""}:                      "X",
		{"告警中心", "alerts@example.com"}:    "告",
		{"", "123robot@example.com"}:      "1",
	}
	for input, want := range cases {
		if got := avatarLetter(input[0], input[1]); got != want {
			t.Errorf("avatarLetter(%q, %q) = %q, want %q", input[0], input[1], got, want)
		}
	}
}

func TestFormatByteSize(t *testing.T) {
	cases := map[int]string{0: "0 B", 999: "999 B", 1000: "1 KB", 1536: "1 KB", 123456: "123 KB", 5_000_000: "5 MB", 2_500_000_000: "2 GB"}
	for n, want := range cases {
		if got := formatByteSize(n); got != want {
			t.Errorf("formatByteSize(%d) = %q, want %q", n, got, want)
		}
	}
}
