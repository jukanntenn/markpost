package post

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"mime"
	"mime/multipart"
	"net/textproto"
	"slices"
	"strings"
	"testing"
	"time"

	"markpost/internal/config"
	"markpost/internal/domain/post"
	"markpost/internal/infra"
	"markpost/internal/service"

	"gorm.io/gorm"
)

// testEmail is a message a test describes in parts.
type testEmail struct {
	from, to, cc, subject, date, messageID string
	text, html                             string
	// inlineCID names an inline PNG image, inlineImage its bytes. The image
	// is testPNG when inlineImage is empty.
	inlineCID   string
	inlineImage []byte
	attachments map[string][]byte
}

const testPNG = "\x89PNG\r\n\x1a\nfake"

type mimePart struct {
	contentType, disposition, contentID, body string
	base64                                    bool
}

func writePart(t *testing.T, w *multipart.Writer, p mimePart) {
	t.Helper()
	h := textproto.MIMEHeader{}
	h.Set("Content-Type", p.contentType)
	if p.disposition != "" {
		h.Set("Content-Disposition", p.disposition)
	}
	if p.contentID != "" {
		h.Set("Content-ID", p.contentID)
	}
	if p.base64 {
		h.Set("Content-Transfer-Encoding", "base64")
	}
	part, err := w.CreatePart(h)
	if err != nil {
		t.Fatalf("create part: %v", err)
	}
	body := p.body
	if p.base64 {
		body = base64.StdEncoding.EncodeToString([]byte(body))
	}
	if _, err := part.Write([]byte(body)); err != nil {
		t.Fatalf("write part: %v", err)
	}
}

// writeMultipart makes buf's body a multipart message of the subtype, and
// returns the boundary.
func writeMultipart(t *testing.T, buf *bytes.Buffer, subtype string, write func(*multipart.Writer)) string {
	t.Helper()
	w := multipart.NewWriter(buf)
	fmt.Fprintf(buf, "Content-Type: multipart/%s; boundary=%q\r\n\r\n", subtype, w.Boundary())
	write(w)
	if err := w.Close(); err != nil {
		t.Fatalf("close multipart/%s: %v", subtype, err)
	}
	return w.Boundary()
}

// writeNested writes a multipart message of the subtype as a part of w.
func writeNested(t *testing.T, w *multipart.Writer, subtype string, write func(*multipart.Writer)) {
	t.Helper()
	var body bytes.Buffer
	boundary := writeMultipart(t, &body, subtype, write)
	writePart(t, w, mimePart{
		contentType: fmt.Sprintf("multipart/%s; boundary=%q", subtype, boundary),
		body:        body.String(),
	})
}

// buildTestEmail renders a message as the MIME machine mail takes: the body
// is alternative where there is text and HTML, related where there are inline
// images, and mixed where there are attachments.
func buildTestEmail(t *testing.T, e testEmail) []byte {
	t.Helper()
	var buf bytes.Buffer
	for _, h := range [][2]string{
		{"From", e.from}, {"To", e.to}, {"Cc", e.cc}, {"Subject", e.subject},
		{"Date", e.date}, {"Message-ID", e.messageID},
	} {
		if h[1] != "" {
			fmt.Fprintf(&buf, "%s: %s\r\n", h[0], h[1])
		}
	}
	buf.WriteString("MIME-Version: 1.0\r\n")

	body := func(w *multipart.Writer) {
		if e.text != "" {
			writePart(t, w, mimePart{contentType: "text/plain; charset=utf-8", body: e.text})
		}
		if e.html != "" {
			writePart(t, w, mimePart{contentType: "text/html; charset=utf-8", body: e.html})
		}
	}
	content := body
	switch {
	case len(e.attachments) > 0 || e.inlineCID != "" || (e.text != "" && e.html != ""):
		if e.text != "" && e.html != "" {
			inner := content
			content = func(w *multipart.Writer) { writeNested(t, w, "alternative", inner) }
		}
		if e.inlineCID != "" {
			image := e.inlineImage
			if len(image) == 0 {
				image = []byte(testPNG)
			}
			inner := content
			content = func(w *multipart.Writer) {
				writeNested(t, w, "related", func(rel *multipart.Writer) {
					inner(rel)
					writePart(t, rel, mimePart{
						contentType: "image/png",
						disposition: mime.FormatMediaType("inline", map[string]string{"filename": "logo.png"}),
						contentID:   "<" + e.inlineCID + ">",
						body:        string(image),
						base64:      true,
					})
				})
			}
		}
		if len(e.attachments) > 0 {
			inner := content
			content = func(w *multipart.Writer) {
				inner(w)
				for _, name := range slices.Sorted(maps.Keys(e.attachments)) {
					writePart(t, w, mimePart{
						contentType: "application/octet-stream",
						disposition: mime.FormatMediaType("attachment", map[string]string{"filename": name}),
						body:        string(e.attachments[name]),
					})
				}
			}
			writeMultipart(t, &buf, "mixed", content)
		} else if e.inlineCID != "" {
			writeMultipart(t, &buf, "related", content)
		} else {
			writeMultipart(t, &buf, "alternative", content)
		}
	case e.html != "":
		buf.WriteString("Content-Type: text/html; charset=utf-8\r\n\r\n" + e.html)
	default:
		buf.WriteString("Content-Type: text/plain; charset=utf-8\r\n\r\n" + e.text)
	}
	return buf.Bytes()
}

func setupEmailService(t *testing.T) (*Service, post.EmailRepository, *gorm.DB, *mockEnqueuer) {
	t.Helper()
	db := infra.SetupTestDB(t)
	emailRepo := infra.NewPostEmailRepository(db)
	enqueuer := &mockEnqueuer{}
	svc := NewService(infra.NewPostRepository(db), enqueuer, WithEmailRepository(emailRepo))
	return svc, emailRepo, db, enqueuer
}

func createEmailForRender(t *testing.T, msg testEmail) (*Service, string) {
	t.Helper()
	svc, _, db, _ := setupEmailService(t)
	qid, err := svc.CreateEmailPost(context.Background(), buildTestEmail(t, msg), post.NotifyTypeFailure, createTestUser(t, db))
	if err != nil {
		t.Fatalf("CreateEmailPost: %v", err)
	}
	return svc, qid
}

func renderEmailDocument(t *testing.T, svc *Service, qid string) (RenderedPost, string) {
	t.Helper()
	page, err := svc.RenderPost(context.Background(), qid)
	if err != nil {
		t.Fatalf("RenderPost: %v", err)
	}
	if page.Kind != post.KindEmail || page.Email == nil {
		t.Fatalf("Kind = %q, Email = %v, want an email page", page.Kind, page.Email)
	}
	return page, page.Email.Document
}

// renderMessage renders a message as the page would, without a database.
func renderMessage(t *testing.T, msg testEmail) *RenderedEmail {
	t.Helper()
	svc := &Service{emailSanitizer: newEmailHTMLSanitizer()}
	page, err := svc.renderEmail(&post.Email{Subject: msg.subject, RawMIME: buildTestEmail(t, msg)})
	if err != nil {
		t.Fatalf("renderEmail: %v", err)
	}
	return page
}

// grafanaEmail is an alert in the shape Grafana sends: HTML only, its logo
// inline, an attachment beside it, and beside the legitimate markup
// everything a sanitizer has to refuse.
func grafanaEmail(messageID string) testEmail {
	return testEmail{
		from:      "Grafana <grafana-alert@bytehome.fun>",
		to:        "grafana@mailrise.xyz",
		subject:   "[RESOLVED] Pipeline run failed progress (1 progress warning) (Grafana )",
		date:      "Sat, 19 Dec 2026 14:39:50 +0000",
		messageID: messageID,
		html: "<html><head><style>body{font-family:Arial}.btn{display:inline-block;padding:12px}</style></head>" +
			"<body bgcolor=\"#eef0f3\">" +
			"<div class=\"wrap\" style=\"color:#333;background-color:#f4f4f5\">" +
			"<table width=\"100%\" cellpadding=\"0\" cellspacing=\"0\" border=\"0\" align=\"center\">" +
			"<tr><td style=\"padding:16px;mso-line-height-rule:exactly\" bgcolor=\"#ffffff\">" +
			"<font face=\"Arial, Helvetica, sans-serif\" color=\"#333333\" size=\"2\">Label</font>" +
			"<img src=\"cid:logo\" alt=\"Grafana\" width=\"64\" height=\"64\">" +
			"<img src=\"https://img.example/chart.png\" alt=\"chart\">" +
			"<a href=\"https://grafana.example/a/alert\">View alert</a>" +
			"<a href=\"javascript:alert(1)\">bad</a>" +
			"<a href=\"mailto:ops@example.com\">mail</a>" +
			"<a href=\"/relative/path\">relative</a>" +
			"<a href=\"#top\">top</a>" +
			"</td></tr></table></div>" +
			"<script>alert(1)</script><iframe src=\"https://evil.example\"></iframe>" +
			"<form action=\"https://evil.example\"><input name=\"q\"><button>go</button></form>" +
			"<meta http-equiv=\"refresh\" content=\"0;url=https://evil.example\">" +
			"<style>@media (max-width:600px){.btn{display:block}}</style>" +
			"<title>The subject again</title>" +
			"</body></html>",
		inlineCID:   "logo",
		attachments: map[string][]byte{"report.pdf": []byte("%PDF-1.4 fake")},
	}
}

const emailHeaderCSP = `<meta http-equiv="Content-Security-Policy" content="default-src &#39;none&#39;; img-src data: https:; ` +
	`style-src &#39;unsafe-inline&#39;; script-src &#39;none&#39;; form-action &#39;none&#39;; base-uri &#39;none&#39;">`

func TestParseEmail(t *testing.T) {
	t.Run("reads the header fields", func(t *testing.T) {
		msg, err := parseEmail([]byte("From: Grafana <grafana-alert@bytehome.fun>\r\n" +
			"To: \"Doe, John\" <john@example.com>, jane@example.com\r\nCc: ops@example.com\r\n" +
			"Subject: [RESOLVED] Pipeline run failed\r\nDate: Sat, 19 Dec 2026 14:39:50 +0000\r\n" +
			"Message-ID: <m1@example.com>\r\n\r\nbody\r\n"))
		if err != nil {
			t.Fatalf("parseEmail: %v", err)
		}
		if msg.fromName != "Grafana" || msg.fromAddress != "grafana-alert@bytehome.fun" {
			t.Errorf("From = %q <%q>", msg.fromName, msg.fromAddress)
		}
		if msg.toAddrs != `"Doe, John" <john@example.com>, jane@example.com` || msg.ccAddrs != "ops@example.com" {
			t.Errorf("To = %q, Cc = %q", msg.toAddrs, msg.ccAddrs)
		}
		if msg.subject != "[RESOLVED] Pipeline run failed" || msg.messageID != "m1@example.com" || msg.text != "body\n" {
			t.Errorf("subject = %q, messageID = %q, text = %q", msg.subject, msg.messageID, msg.text)
		}
		if msg.sentAt == nil || !msg.sentAt.Equal(time.Date(2026, 12, 19, 14, 39, 50, 0, time.UTC)) {
			t.Errorf("SentAt = %v, want the Date header", msg.sentAt)
		}
	})

	for name, tc := range map[string]struct {
		subject, want string
	}{
		"a B-encoded UTF-8 subject":   {mime.BEncoding.Encode("UTF-8", "构建失败"), "构建失败"},
		"a Q-encoded Latin-1 subject": {"=?iso-8859-1?q?caf=E9?=", "café"},
		"an undecodable encoded-word": {"=?x-unknown?b?", "=?x-unknown?b?"},
	} {
		t.Run("decodes "+name, func(t *testing.T) {
			msg, err := parseEmail([]byte("From: ci@example.com\r\nSubject: " + tc.subject + "\r\n\r\nbody\r\n"))
			if err != nil {
				t.Fatalf("parseEmail: %v", err)
			}
			if msg.subject != tc.want {
				t.Errorf("subject = %q, want %q", msg.subject, tc.want)
			}
		})
	}

	t.Run("shows a sender that names no address as it wrote itself", func(t *testing.T) {
		msg, err := parseEmail([]byte("From: " + mime.BEncoding.Encode("UTF-8", "系统") + "\r\nTo: undisclosed-recipients:;\r\n\r\nbody\r\n"))
		if err != nil {
			t.Fatalf("parseEmail: %v", err)
		}
		if msg.fromName != "系统" || msg.fromAddress != "" {
			t.Errorf("From = %q <%q>, want the decoded name and no address", msg.fromName, msg.fromAddress)
		}
		if msg.toAddrs != "undisclosed-recipients:;" {
			t.Errorf("To = %q, want the header as sent", msg.toAddrs)
		}
	})

	for name, raw := range map[string][]byte{
		"empty":                               {},
		"a JSON document":                     []byte(`{"title":"x"}`),
		"plain text":                          []byte("hello world\n"),
		"binary":                              bytes.Repeat([]byte{0x00, 0xff, 0x81}, 64),
		"a header block without a mail field": []byte("Content-Type: application/json\r\n\r\n{}\r\n"),
		"a part with a malformed header": []byte("From: a@example.com\r\nContent-Type: multipart/mixed; boundary=\"b\"\r\n\r\n" +
			"--b\r\nnot a header\r\n\r\nmore\r\n--b--\r\n"),
	} {
		t.Run("rejects "+name, func(t *testing.T) {
			if _, err := parseEmail(raw); err == nil {
				t.Errorf("parseEmail(%q) accepted what is not a message", raw)
			}
		})
	}
}

func TestEmailExcerpt(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"joins the lines":          {"line 1\r\n\r\n\r\nline 2  line 3\n", "line 1 line 2 line 3"},
		"trims":                    {"  padded  ", "padded"},
		"is empty for no text":     {" \n\t", ""},
		"collapses Unicode spaces": {"a\u00a0b\u3000c", "a b c"},
		"leaves out table borders": {"\n--- Title ---\n=== ===\nbody - a_b", "Title body - a_b"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := emailExcerpt(tc.text); got != tc.want {
				t.Errorf("emailExcerpt(%q) = %q, want %q", tc.text, got, tc.want)
			}
		})
	}

	t.Run("caps the excerpt and marks the cut", func(t *testing.T) {
		got := emailExcerpt(strings.Repeat("字", emailExcerptMaxRunes+5))
		if want := strings.Repeat("字", emailExcerptMaxRunes) + "…"; got != want {
			t.Errorf("excerpt is %d runes and ends %q, want %d runes ending with an ellipsis", len([]rune(got)), got[len([]rune(got))-1:], emailExcerptMaxRunes)
		}
	})
}

func TestEmailTitle(t *testing.T) {
	for name, tc := range map[string]struct {
		subject string
		max     int
		want    string
	}{
		"is the subject":           {"  Alert  ", 150, "Alert"},
		"stands in for no subject": {" \t", 150, emailNoSubject},
		"is cut to the limit":      {"告警", 1, "告"},
		"is whole without a limit": {"告警", 0, "告警"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := emailTitle(tc.subject, tc.max); got != tc.want {
				t.Errorf("emailTitle(%q, %d) = %q, want %q", tc.subject, tc.max, got, tc.want)
			}
		})
	}
}

func TestService_CreateEmailPost(t *testing.T) {
	ctx := context.Background()

	t.Run("stores the message and its header fields", func(t *testing.T) {
		svc, emailRepo, db, enqueuer := setupEmailService(t)
		uid := createTestUser(t, db)
		raw := buildTestEmail(t, grafanaEmail("<m1@example.com>"))

		qid, err := svc.CreateEmailPost(ctx, raw, post.NotifyTypeWarning, uid)
		if err != nil {
			t.Fatalf("CreateEmailPost: %v", err)
		}

		p, err := svc.postRepo.GetByQID(ctx, qid)
		if err != nil {
			t.Fatalf("GetByQID: %v", err)
		}
		if p.Kind != post.KindEmail || p.UserID != uid {
			t.Errorf("post = kind %q, user %d; want email, %d", p.Kind, p.UserID, uid)
		}
		if p.Title != "[RESOLVED] Pipeline run failed progress (1 progress warning) (Grafana )" {
			t.Errorf("Title = %q, want the subject", p.Title)
		}
		if strings.ContainsRune(p.Body, '\n') || !strings.Contains(p.Body, "View alert") {
			t.Errorf("Body = %q, want a single-paragraph excerpt of the message", p.Body)
		}

		e, err := emailRepo.GetEmailByPostID(ctx, p.ID)
		if err != nil {
			t.Fatalf("GetEmailByPostID: %v", err)
		}
		if e.UserID != uid || e.MessageID != "m1@example.com" {
			t.Errorf("UserID = %d, MessageID = %q", e.UserID, e.MessageID)
		}
		if e.FromName != "Grafana" || e.FromAddress != "grafana-alert@bytehome.fun" {
			t.Errorf("From = %q <%q>", e.FromName, e.FromAddress)
		}
		if e.ToAddrs != "grafana@mailrise.xyz" || e.CcAddrs != "" {
			t.Errorf("To = %q, Cc = %q", e.ToAddrs, e.CcAddrs)
		}
		if e.SentAt == nil || !e.SentAt.Equal(time.Date(2026, 12, 19, 14, 39, 50, 0, time.UTC)) {
			t.Errorf("SentAt = %v, want the Date header", e.SentAt)
		}
		if e.NotifyType != post.NotifyTypeWarning {
			t.Errorf("NotifyType = %q, want warning", e.NotifyType)
		}
		if !bytes.Equal(e.RawMIME, raw) {
			t.Errorf("RawMIME = %d bytes, want the %d bytes submitted", len(e.RawMIME), len(raw))
		}

		if len(enqueuer.jobs) != 1 {
			t.Fatalf("enqueued %d jobs, want 1", len(enqueuer.jobs))
		}
		if job := enqueuer.jobs[0]; job.Title != p.Title || job.Body != p.Body || job.PostQID != qid || job.UserID != uid {
			t.Errorf("job = %+v, want the post's title, excerpt, qid and owner", job)
		}
	})

	t.Run("keeps the whole subject and cuts only the title", func(t *testing.T) {
		svc, emailRepo, db, _ := setupEmailService(t)
		subject := strings.Repeat("告", config.Get().Post.TitleMaxLength+50)
		qid, err := svc.CreateEmailPost(ctx, buildTestEmail(t, testEmail{from: "a@example.com", subject: subject, text: "body"}), post.NotifyTypeInfo, createTestUser(t, db))
		if err != nil {
			t.Fatalf("CreateEmailPost: %v", err)
		}
		p, _ := svc.postRepo.GetByQID(ctx, qid)
		if len([]rune(p.Title)) != config.Get().Post.TitleMaxLength {
			t.Errorf("title is %d runes, want the %d of the title limit", len([]rune(p.Title)), config.Get().Post.TitleMaxLength)
		}
		e, _ := emailRepo.GetEmailByPostID(ctx, p.ID)
		if e.Subject != subject {
			t.Errorf("Subject = %d runes, want the whole %d-rune subject", len([]rune(e.Subject)), len([]rune(subject)))
		}
	})

	t.Run("decodes an RFC 2047 subject", func(t *testing.T) {
		svc, _, db, _ := setupEmailService(t)
		qid, err := svc.CreateEmailPost(ctx, []byte("From: ci@example.com\r\nSubject: "+mime.BEncoding.Encode("UTF-8", "构建失败")+"\r\n\r\nbody\r\n"), post.NotifyTypeInfo, createTestUser(t, db))
		if err != nil {
			t.Fatalf("CreateEmailPost: %v", err)
		}
		p, _ := svc.postRepo.GetByQID(ctx, qid)
		if p.Title != "构建失败" {
			t.Errorf("Title = %q, want the decoded subject", p.Title)
		}
	})

	t.Run("a message without a subject", func(t *testing.T) {
		svc, _, db, _ := setupEmailService(t)
		qid, err := svc.CreateEmailPost(ctx, []byte("From: a@example.com\r\n\r\nbody\r\n"), post.NotifyTypeInfo, createTestUser(t, db))
		if err != nil {
			t.Fatalf("CreateEmailPost: %v", err)
		}
		p, _ := svc.postRepo.GetByQID(ctx, qid)
		if p.Title != emailNoSubject {
			t.Errorf("Title = %q, want %q", p.Title, emailNoSubject)
		}
	})

	t.Run("rejects what is not a message", func(t *testing.T) {
		svc, _, db, enqueuer := setupEmailService(t)
		uid := createTestUser(t, db)
		for name, raw := range map[string][]byte{
			"empty":           {},
			"a JSON document": []byte(`{"title":"x"}`),
			"plain text":      []byte("hello world\n"),
			"binary":          bytes.Repeat([]byte{0x00, 0xff, 0x81}, 64),
		} {
			qid, err := svc.CreateEmailPost(ctx, raw, post.NotifyTypeInfo, uid)
			var se *service.Error
			if !errors.As(err, &se) || se.Code != service.ErrValidation {
				t.Errorf("%s: err = %v, want a validation error", name, err)
				continue
			}
			if len(se.Details) != 1 || se.Details[0].Field != "raw" || se.Details[0].Code != ErrEmailUnparseable {
				t.Errorf("%s: details = %+v, want raw/email_unparseable", name, se.Details)
			}
			if qid != "" {
				t.Errorf("%s: qid = %q, want none", name, qid)
			}
		}
		var count int64
		db.Model(&post.Post{}).Count(&count)
		if count != 0 || len(enqueuer.jobs) != 0 {
			t.Errorf("stored %d posts and enqueued %d jobs, want none", count, len(enqueuer.jobs))
		}
	})

	t.Run("a truncated message is still stored", func(t *testing.T) {
		svc, _, db, _ := setupEmailService(t)
		raw := []byte("From: a@example.com\r\nSubject: x\r\nContent-Type: multipart/mixed; boundary=\"b\"\r\n\r\n" +
			"--b\r\nContent-Type: text/plain\r\n\r\nhello\r\n--b\r\nContent-Type: text/ht")
		if qid, err := svc.CreateEmailPost(ctx, raw, post.NotifyTypeInfo, createTestUser(t, db)); err != nil || qid == "" {
			t.Errorf("CreateEmailPost = %q, %v; want the message stored", qid, err)
		}
	})

	t.Run("the same message is stored once", func(t *testing.T) {
		svc, _, db, enqueuer := setupEmailService(t)
		uid := createTestUser(t, db)
		raw := buildTestEmail(t, testEmail{from: "a@example.com", subject: "s", text: "body", messageID: "<once@example.com>"})

		first, err := svc.CreateEmailPost(ctx, raw, post.NotifyTypeInfo, uid)
		if err != nil {
			t.Fatalf("first: %v", err)
		}
		again, err := svc.CreateEmailPost(ctx, raw, post.NotifyTypeFailure, uid)
		if err != nil {
			t.Fatalf("again: %v", err)
		}
		if again != first {
			t.Errorf("a re-delivery created %q beside %q", again, first)
		}
		if len(enqueuer.jobs) != 1 {
			t.Errorf("enqueued %d jobs, want 1: nothing is delivered twice", len(enqueuer.jobs))
		}
	})

	t.Run("a message without a Message-ID is stored each time", func(t *testing.T) {
		svc, _, db, _ := setupEmailService(t)
		uid := createTestUser(t, db)
		raw := buildTestEmail(t, testEmail{from: "a@example.com", subject: "s", text: "body"})
		first, err := svc.CreateEmailPost(ctx, raw, post.NotifyTypeInfo, uid)
		second, err2 := svc.CreateEmailPost(ctx, raw, post.NotifyTypeInfo, uid)
		if err != nil || err2 != nil {
			t.Fatalf("CreateEmailPost: %v, %v", err, err2)
		}
		if first == "" || first == second {
			t.Errorf("qids = %q, %q, want two distinct posts", first, second)
		}
	})

	t.Run("a message belongs to each of its recipients separately", func(t *testing.T) {
		svc, _, db, _ := setupEmailService(t)
		raw := buildTestEmail(t, testEmail{from: "a@example.com", subject: "s", text: "body", messageID: "<shared@example.com>"})
		a, _ := svc.CreateEmailPost(ctx, raw, post.NotifyTypeInfo, createTestUser(t, db, 1))
		b, _ := svc.CreateEmailPost(ctx, raw, post.NotifyTypeInfo, createTestUser(t, db, 2))
		if a == "" || a == b {
			t.Errorf("qids = %q, %q, want a post per user", a, b)
		}
	})

	t.Run("a markdown post stays a markdown post", func(t *testing.T) {
		svc, _, db, _ := setupEmailService(t)
		qid, err := svc.CreatePost(ctx, "T", "B", createTestUser(t, db))
		if err != nil {
			t.Fatalf("CreatePost: %v", err)
		}
		p, _ := svc.postRepo.GetByQID(ctx, qid)
		if p.Kind != post.KindMarkdown {
			t.Errorf("Kind = %q, want markdown", p.Kind)
		}
	})
}

func TestService_CreateEmailPost_WithoutEmailRepository(t *testing.T) {
	svc, _, db := setupPostService(t)
	uid := createTestUser(t, db)
	if _, err := svc.CreateEmailPost(context.Background(), []byte("From: a@example.com\r\n\r\nbody\r\n"), post.NotifyTypeInfo, uid); err == nil {
		t.Error("expected an error without an email repository")
	}
}

func TestService_RenderPost_Email(t *testing.T) {
	ctx := context.Background()

	t.Run("renders the page data", func(t *testing.T) {
		svc, qid := createEmailForRender(t, grafanaEmail("<m1@example.com>"))
		page, doc := renderEmailDocument(t, svc, qid)
		e := page.Email

		if p, _ := svc.postRepo.GetByQID(ctx, qid); page.Title != p.Title {
			t.Errorf("Title = %q, want the post's", page.Title)
		}
		if e.Subject != "[RESOLVED] Pipeline run failed progress (1 progress warning) (Grafana )" {
			t.Errorf("Subject = %q, want the whole subject", e.Subject)
		}
		if e.FromName != "Grafana" || e.FromAddress != "grafana-alert@bytehome.fun" || e.ToAddrs != "grafana@mailrise.xyz" {
			t.Errorf("sender = %q <%q> to %q", e.FromName, e.FromAddress, e.ToAddrs)
		}
		if e.MessageID != "m1@example.com" || e.SentAt == nil {
			t.Errorf("MessageID = %q, SentAt = %v", e.MessageID, e.SentAt)
		}
		// The sheet is painted before the message's own styles, so they win.
		if !strings.HasPrefix(doc, "<!doctype html><html><head><meta charset=\"utf-8\">"+emailHeaderCSP+"<style>"+emailSheetTheme) || !strings.HasSuffix(doc, "</body></html>") {
			t.Errorf("document is not a complete document on the sheet:\n%s", doc)
		}
	})

	t.Run("sanitizes the message and keeps what the frame may show", func(t *testing.T) {
		svc, qid := createEmailForRender(t, grafanaEmail("<m1@example.com>"))
		_, doc := renderEmailDocument(t, svc, qid)

		for _, gone := range []string{"<script", "<iframe", "<input", "<button", ">go</body>", "http-equiv=\"refresh\"", "javascript:", "evil.example", "mso-", "The subject again"} {
			if strings.Contains(doc, gone) {
				t.Errorf("document keeps %s\n%s", gone, doc)
			}
		}
		for _, kept := range []string{
			// The page the message was written on is not carried: on the dark
			// page it would be a lighter box around the message. What it draws
			// itself is, written as it was and for the dark theme both.
			"body{font-family:Arial}.btn{display:inline-block;padding:12px}",
			"@media (max-width:600px){.btn{display:block}}",
			`<div class="wrap" style="color: #333; color:light-dark(#333, #ebebeb); background-color: #f4f4f5; background-color:light-dark(#f4f4f5, #37373d)">`,
			`<table width="100%" cellpadding="0" cellspacing="0" border="0" align="center">`,
			`<td style="padding: 16px; background-color:#ffffff;background-color:light-dark(#ffffff, #3d3d3d)" bgcolor="#ffffff">`,
			// x/net sorts the attributes of formatting elements.
			`<font color="#333333" face="Arial, Helvetica, sans-serif" size="2" style="color:#333333;color:light-dark(#333333, #ebebeb)">Label</font>`,
			`<img referrerpolicy="no-referrer" src="data:image/png;base64,` + base64.StdEncoding.EncodeToString([]byte(testPNG)) + `" alt="Grafana" width="64" height="64"/>`,
			`<img referrerpolicy="no-referrer" src="https://img.example/chart.png" alt="chart"/>`,
			// A link without a usable href loses the link and keeps its text.
			`<a href="https://grafana.example/a/alert" rel="nofollow noreferrer noopener" target="_blank">View alert</a>bad` +
				`<a href="mailto:ops@example.com" rel="nofollow">mail</a>relative<a href="#top" rel="nofollow">top</a>`,
		} {
			if !strings.Contains(doc, kept) {
				t.Errorf("document is missing %s\n%s", kept, doc)
			}
		}
		if strings.Contains(doc, "eef0f3") {
			t.Errorf("the page the message was written on is carried\n%s", doc)
		}
		if sheet, own := strings.Index(doc, emailSheetTheme), strings.Index(doc, "body{font-family:Arial}"); sheet < 0 || own < sheet {
			t.Errorf("the message's own styles must follow the frame's sheet\n%s", doc)
		}
	})

	t.Run("drops the references it cannot follow", func(t *testing.T) {
		svc, qid := createEmailForRender(t, testEmail{
			from: "a@example.com", subject: "s",
			html: `<p><img src="cid:missing" alt="gone">` +
				`<img srcset="cid:missing 2x" src="https://img.example/y.png" alt="candidates">` +
				`<a href="cid:missing">link</a></p>`,
		})
		_, doc := renderEmailDocument(t, svc, qid)
		if strings.Contains(doc, "cid:") || strings.Contains(doc, "srcset") {
			t.Errorf("document keeps a reference it cannot follow\n%s", doc)
		}
		for _, kept := range []string{
			`<img referrerpolicy="no-referrer" alt="gone"/>`,
			`<img referrerpolicy="no-referrer" src="https://img.example/y.png" alt="candidates"/>`,
			">link</p>",
		} {
			if !strings.Contains(doc, kept) {
				t.Errorf("document is missing %s\n%s", kept, doc)
			}
		}
	})

	t.Run("the same post renders the same page from the cache", func(t *testing.T) {
		svc, qid := createEmailForRender(t, grafanaEmail("<m1@example.com>"))
		first, _ := svc.RenderPost(ctx, qid)
		second, _ := svc.RenderPost(ctx, qid)
		if first.ETag != second.ETag || first.HTML != second.HTML {
			t.Error("two renders of one post differ")
		}
		_, html, etag, _, err := svc.RenderPostHTML(ctx, qid)
		if err != nil || html != first.HTML || etag != first.ETag {
			t.Errorf("RenderPostHTML = %d bytes, %q, %v; want the frame document of RenderPost", len(html), etag, err)
		}
	})

	t.Run("the ETag covers every field the page shows", func(t *testing.T) {
		svc, emailRepo, db, _ := setupEmailService(t)
		qid, err := svc.CreateEmailPost(ctx, buildTestEmail(t, grafanaEmail("<m1@example.com>")), post.NotifyTypeFailure, createTestUser(t, db))
		if err != nil {
			t.Fatalf("CreateEmailPost: %v", err)
		}
		before, _ := svc.RenderPost(ctx, qid)
		// The sender is page data outside the frame document: a second service
		// must see a change of it in the page's ETag.
		p, _ := svc.postRepo.GetByQID(ctx, qid)
		if err := db.Model(&post.Email{}).Where("post_id = ?", p.ID).Update("from_name", "Someone else").Error; err != nil {
			t.Fatalf("update sender: %v", err)
		}
		after, err := NewService(infra.NewPostRepository(db), nil, WithEmailRepository(emailRepo)).RenderPost(ctx, qid)
		if err != nil {
			t.Fatalf("RenderPost: %v", err)
		}
		if after.ETag == before.ETag || after.Email.FromName != "Someone else" {
			t.Errorf("after the sender changed: ETag %q (was %q), FromName %q", after.ETag, before.ETag, after.Email.FromName)
		}
	})
}

func TestRenderEmail(t *testing.T) {
	t.Run("a text message is shown as text", func(t *testing.T) {
		doc := renderMessage(t, testEmail{subject: "s", text: "line 1\r\n<b>not markup</b> & more"}).Document
		if !strings.Contains(doc, "<pre class=\"mp-plain\">line 1\n&lt;b&gt;not markup&lt;/b&gt; &amp; more</pre>") {
			t.Errorf("text message is not shown as escaped text\n%s", doc)
		}
	})

	t.Run("an HTML part that sanitizes to nothing falls back to the text", func(t *testing.T) {
		doc := renderMessage(t, testEmail{subject: "s", text: "the text part",
			html: `<script>alert(1)</script><iframe src="https://evil.example"></iframe>`}).Document
		if !strings.Contains(doc, "the text part") || !strings.Contains(doc, `class="mp-plain"`) {
			t.Errorf("document does not fall back to the text part\n%s", doc)
		}
	})

	t.Run("a message without content says so", func(t *testing.T) {
		doc := renderMessage(t, testEmail{subject: "s", text: " "}).Document
		if !strings.Contains(doc, "This message has no displayable content") {
			t.Errorf("document = %s, want the empty notice", doc)
		}
	})

	t.Run("a message that no longer parses says so", func(t *testing.T) {
		svc := &Service{emailSanitizer: newEmailHTMLSanitizer()}
		page, err := svc.renderEmail(&post.Email{RawMIME: []byte("\x00\xff\x81")})
		if err != nil {
			t.Fatalf("renderEmail: %v", err)
		}
		if !strings.Contains(page.Document, "This message could not be displayed") {
			t.Errorf("document = %s, want the unrenderable notice", page.Document)
		}
	})

	t.Run("markup nested past the HTML parser's limit falls back to the text", func(t *testing.T) {
		doc := renderMessage(t, testEmail{subject: "s", text: "the text part",
			html: strings.Repeat("<div>", 600) + "<p>deep</p>" + strings.Repeat("</div>", 600)}).Document
		if strings.Contains(doc, "<div") || !strings.Contains(doc, "the text part") {
			t.Errorf("document does not fall back to the text part:\n%s", doc)
		}
	})

	t.Run("a style block cannot end its element early", func(t *testing.T) {
		doc := renderMessage(t, testEmail{subject: "s",
			html: "<style>a{content:\"</styleX\"}</style><p>ok</p>"}).Document
		if got := strings.Count(strings.ToLower(doc), "</style"); got != 1 {
			t.Errorf("document has %d style end tags, want the one that closes its stylesheet\n%s", got, doc)
		}
		if !strings.Contains(doc, "<p>ok</p>") {
			t.Errorf("document is missing the body\n%s", doc)
		}
	})

	t.Run("what a message sets on its body shows without the element", func(t *testing.T) {
		doc := renderMessage(t, testEmail{subject: "s", html: `<body bgcolor="#eef0f3" text="#333333" style="margin:0;padding:24px;font-family:Helvetica,Arial,sans-serif;position:fixed;opacity:0;behavior:url(#x)">Hi</body>`}).Document
		// The sanitizer writes the style declarations in its own form, and the
		// carry adds the dark theme's beside the colours; the light page the
		// message was written on is left out.
		want := "body{color:#333333; color:light-dark(#333333, #ebebeb);margin: 0;padding: 24px;font-family: Helvetica,Arial,sans-serif}"
		if !strings.Contains(doc, want) {
			t.Errorf("document is missing the body's rule %s\n%s", want, doc)
		}
		if sheet, own := strings.Index(doc, emailSheetTheme), strings.Index(doc, want); sheet < 0 || own < sheet {
			t.Errorf("the message's body rule must follow the frame's sheet\n%s", doc)
		}
		// What would hide the body or lift it out of the flow, a property the
		// sanitizer knows, and the light page are not carried.
		for _, gone := range []string{"position", "opacity", "behavior", "#eef0f3"} {
			if strings.Contains(doc, gone) {
				t.Errorf("document keeps %s\n%s", gone, doc)
			}
		}
	})

	t.Run("a message is carried into the theme unless it says otherwise", func(t *testing.T) {
		for name, tc := range map[string]struct {
			html string
			// theme is whether the message lies on the theme's sheet or, shown as written, on light paper.
			theme bool
			// carried and asWritten are what the document shows of the message.
			carried, asWritten string
		}{
			"one whose colours the carry reads": {
				html:      `<body style="background:#fff;color:#000"><table bgcolor="#f5f5f5"><tr><td>a</td></tr></table></body>`,
				theme:     true,
				carried:   `body{color: #000; color:light-dark(#000, #ebebeb)}`,
				asWritten: `<table bgcolor="#f5f5f5" style="background-color:#f5f5f5;background-color:light-dark(#f5f5f5, #3a3a3a)">`,
			},
			"one written on a dark page keeps it": {
				html:    `<body style="background:#111;color:#fff"><p>x</p></body>`,
				theme:   true,
				carried: `body{background: #111;color: #fff}`,
			},
			"one with a background image": {
				html:      `<style>.hero{background:url("https://img.example/hero.png")}</style><p class="hero">x</p>`,
				asWritten: `.hero{background:url("https://img.example/hero.png")}`,
			},
			"one whose colour is a variable": {
				html:      `<style>.t{color:var(--text)}</style><p class="t">x</p>`,
				asWritten: `.t{color:var(--text)}`,
			},
			"one that declares itself for light": {
				html:      `<style>:root{color-scheme:only light}</style><p style="color:#000">x</p>`,
				asWritten: `<p style="color: #000">x</p>`,
			},
			"one that brings the theme itself": {
				html:      `<style>@media (prefers-color-scheme:dark){body{background:#111}}</style><p style="color:#222">x</p>`,
				theme:     true,
				asWritten: `<p style="color: #222">x</p>`,
			},
		} {
			t.Run(name, func(t *testing.T) {
				doc := renderMessage(t, testEmail{subject: "s", html: tc.html}).Document
				if theme := strings.Contains(doc, "<style>"+emailSheetTheme); theme != tc.theme {
					t.Errorf("on the theme's sheet = %v, want %v\n%s", theme, tc.theme, doc)
				}
				if onPaper := strings.Contains(doc, "<style>"+emailSheetPaper); onPaper == tc.theme {
					t.Errorf("on light paper = %v, want %v\n%s", onPaper, !tc.theme, doc)
				}
				if tc.carried != "" && !strings.Contains(doc, tc.carried) {
					t.Errorf("document is missing the carried %s\n%s", tc.carried, doc)
				}
				if tc.asWritten != "" && !strings.Contains(doc, tc.asWritten) {
					t.Errorf("document is missing the written %s\n%s", tc.asWritten, doc)
				}
			})
		}
	})

	t.Run("markpost's own text follows the theme", func(t *testing.T) {
		doc := renderMessage(t, testEmail{subject: "s", text: "line"}).Document
		if !strings.HasPrefix(doc, "<!doctype html><html><head><meta charset=\"utf-8\">"+emailHeaderCSP+"<style>"+emailSheetTheme) {
			t.Errorf("a text message is not on the theme's sheet:\n%s", doc)
		}
	})

	t.Run("an inline image in a stylesheet is inlined too", func(t *testing.T) {
		doc := renderMessage(t, testEmail{subject: "s", inlineCID: "logo",
			html: `<style>.logo{background-image:url("cid:logo")}</style><i class="logo">x</i>`}).Document
		if !strings.Contains(doc, `background-image:url("data:image/png;base64,`+base64.StdEncoding.EncodeToString([]byte(testPNG))+`")`) {
			t.Errorf("stylesheet keeps the cid: reference\n%s", doc)
		}
	})

	t.Run("an inline image over the limit is not inlined", func(t *testing.T) {
		doc := renderMessage(t, testEmail{subject: "s", inlineCID: "logo",
			inlineImage: bytes.Repeat([]byte(testPNG), maxInlineImageBytes/len(testPNG)+1),
			html:        `<img src="cid:logo" alt="big">`}).Document
		if strings.Contains(doc, "data:image") || !strings.Contains(doc, `<img referrerpolicy="no-referrer" alt="big"/>`) {
			t.Errorf("document = %s, want the image dropped and its alt text kept", doc[:min(len(doc), 600)])
		}
	})
}

func TestService_GetPostSource_Email(t *testing.T) {
	ctx := context.Background()
	svc, _, db, _ := setupEmailService(t)
	uid := createTestUser(t, db)
	raw := buildTestEmail(t, grafanaEmail("<m1@example.com>"))
	emailQID, err := svc.CreateEmailPost(ctx, raw, post.NotifyTypeInfo, uid)
	if err != nil {
		t.Fatalf("CreateEmailPost: %v", err)
	}
	markdownQID, err := svc.CreatePost(ctx, "T", "B", uid)
	if err != nil {
		t.Fatalf("CreatePost: %v", err)
	}

	email, err := svc.GetPostSource(ctx, emailQID)
	if err != nil {
		t.Fatalf("GetPostSource(email): %v", err)
	}
	if email.Kind != post.KindEmail || email.Body != string(raw) || email.Title != "[RESOLVED] Pipeline run failed progress (1 progress warning) (Grafana )" {
		t.Errorf("email source = kind %q, %d bytes, title %q; want the original message", email.Kind, len(email.Body), email.Title)
	}
	markdown, err := svc.GetPostSource(ctx, markdownQID)
	if err != nil {
		t.Fatalf("GetPostSource(markdown): %v", err)
	}
	if markdown.Kind != post.KindMarkdown || markdown.Body != "B" {
		t.Errorf("markdown source = kind %q, body %q", markdown.Kind, markdown.Body)
	}
}
