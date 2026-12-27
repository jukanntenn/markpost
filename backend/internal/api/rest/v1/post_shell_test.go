package v1

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"markpost/internal/config"
	"markpost/internal/domain/post"
	"markpost/internal/web"
)

// renderPostPage renders a post of the given kind through the real templates
// and returns the page with the template's layout whitespace removed.
func renderPostPage(t *testing.T, kind post.Kind) string {
	t.Helper()
	svc := newMockPostService()
	if kind == post.KindEmail {
		svc.email = newEmailRenderedPost()
		_, _ = svc.CreateEmailPost(context.Background(), []byte(testEmailRaw), post.NotifyTypeInfo, 1)
	} else {
		_, _ = svc.CreatePost(context.Background(), "Notes", "Some **markdown**.", 1)
	}
	router := newTestEngine()
	router.LoadHTMLGlob("../../../../templates/*")
	router.GET("/posts/:id", RenderPost(svc))

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/posts/test-qid", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", w.Code, w.Body.String())
	}
	return pageText(w.Body.String())
}

// loadPublicURLConfig loads a complete config that names the deployment's
// public address.
func loadPublicURLConfig(t *testing.T, publicURL string) {
	t.Helper()
	config.ResetForTest()
	t.Cleanup(config.ResetForTest)
	file, err := os.CreateTemp("", "post-page-config-*.toml")
	if err != nil {
		t.Fatalf("create temp config: %v", err)
	}
	_, _ = file.WriteString(`
server.host = "127.0.0.1"
server.port = 7330
server.public_url = "` + publicURL + `"
[db]
driver = "postgresql"
dsn = "placeholder"
[admin]
initial_username = "markpost"
initial_password = "markpost"
[jwt]
access_signing_key = "test-access-key-at-least-32-characters"
refresh_signing_key = "test-refresh-key-at-least-32-characters"
`)
	_ = file.Close()
	t.Cleanup(func() { _ = os.Remove(file.Name()) })
	if err := config.Load(file.Name()); err != nil {
		t.Fatalf("config.Load: %v", err)
	}
}

// TestRenderPost_PagesCarryTheBrand is the shell both post kinds share: the
// lockup above the content and the signature below it link to the deployment's
// public address, or to the project where it names none.
func TestRenderPost_PagesCarryTheBrand(t *testing.T) {
	icon := "/static/markpost." + web.IconHash + ".svg"
	for kind, title := range map[post.Kind]string{
		post.KindMarkdown: "Notes | Markpost",
		post.KindEmail:    "[RESOLVED] Pipeline run failed | Markpost",
	} {
		t.Run(string(kind)+" signs with the project by default", func(t *testing.T) {
			config.ResetForTest()
			t.Cleanup(config.ResetForTest)
			page := renderPostPage(t, kind)
			for _, want := range []string{
				`<html lang="en">`,
				`<title>` + title + `</title>`,
				`<link rel="icon" type="image/svg+xml" href="` + icon + `" />`,
				`<a class="brand" href="` + config.ProjectURL + `"> <img class="brand-mark" src="` + icon + `" alt="" width="24" height="24" /> <span class="brand-name">Markpost</span> </a>`,
				`Powered by <a href="` + config.ProjectURL + `">Markpost</a>`,
			} {
				if !strings.Contains(page, want) {
					t.Errorf("page is missing %q\npage: %s", want, page)
				}
			}
			if strings.Contains(page, "/dashboard") {
				t.Errorf("the page still leads to the dashboard\npage: %s", page)
			}
		})

		t.Run(string(kind)+" signs with the public address", func(t *testing.T) {
			loadPublicURLConfig(t, "https://markpost.cc/")
			page := renderPostPage(t, kind)
			// The lockup and the signature, and nothing else.
			if got := strings.Count(page, `href="https://markpost.cc"`); got != 2 {
				t.Errorf("the page links to the public address %d times, want 2\npage: %s", got, page)
			}
		})
	}

	t.Run("the markdown page keeps its content", func(t *testing.T) {
		config.ResetForTest()
		t.Cleanup(config.ResetForTest)
		page := renderPostPage(t, post.KindMarkdown)
		if !strings.Contains(page, `<div class="content"><h1>Notes</h1>`) {
			t.Errorf("the page lost its content\npage: %s", page)
		}
	})
}

func TestStaticAsset(t *testing.T) {
	router := newTestEngine()
	router.GET("/static/:filename", StaticAsset())

	for url, wantType := range map[string]string{
		"/static/post." + web.CSSHash + ".css":      "text/css; charset=utf-8",
		"/static/email." + web.JSHash + ".js":       "text/javascript; charset=utf-8",
		"/static/markpost." + web.IconHash + ".svg": "image/svg+xml",
		"/static/post.deadbeef.css":                 "",
		"/static/markpost." + web.CSSHash + ".css":  "",
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, nil))
		if wantType == "" {
			if w.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404 for an asset no current hash names", url, w.Code)
			}
			continue
		}
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != wantType || w.Body.Len() == 0 {
			t.Errorf("GET %s = %d %q (%d bytes), want 200 %q with a body", url, w.Code, w.Header().Get("Content-Type"), w.Body.Len(), wantType)
		}
		if cc := w.Header().Get("Cache-Control"); cc != assetCacheControl {
			t.Errorf("GET %s Cache-Control = %q, want %q", url, cc, assetCacheControl)
		}
	}
}
