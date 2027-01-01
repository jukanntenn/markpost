package v1

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"markpost/internal/config"
	"markpost/internal/domain/user"
	"markpost/internal/service"
	"markpost/internal/service/auth"
)

type mockProviderLister struct{ providers []auth.Provider }

func (m *mockProviderLister) Providers() []auth.Provider { return m.providers }

func TestListProviders(t *testing.T) {
	router := newTestEngine()
	router.GET("/oauth/providers", ListProviders(&mockProviderLister{providers: []auth.Provider{
		{ID: "oidc", Configured: true},
		{ID: "github", Configured: false},
	}}))

	config.ResetForTest()
	t.Cleanup(config.ResetForTest)
	file, err := os.CreateTemp("", "oidc-providers-config-*.toml")
	if err != nil {
		t.Fatalf("create temp config: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(file.Name()) })
	_, _ = file.WriteString(`
server.host = "127.0.0.1"
server.port = 7330
[db]
driver = "postgresql"
dsn = "placeholder"
[admin]
initial_username = "markpost"
initial_password = "markpost"
[jwt]
access_signing_key = "test-access-secret-key-min-32-chars!!"
refresh_signing_key = "test-refresh-secret-key-min-32-chars!!"
[delivery]
request_timeout = "5s"
[oauth.oidc]
issuer_url = "https://id.example.com"
client_id = "markpost"
redirect_url = "https://markpost.example.com/auth/callback"
provider_name = "Pocket ID"
`)
	_ = file.Close()
	if err := config.Load(file.Name()); err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/oauth/providers", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var resp ProvidersResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := []ProviderResponse{
		{ID: "oidc", Name: "Pocket ID", Configured: true},
		{ID: "github", Name: "GitHub", Configured: false},
	}
	if len(resp.Providers) != len(want) {
		t.Fatalf("providers = %+v, want %+v", resp.Providers, want)
	}
	for i := range want {
		if resp.Providers[i] != want[i] {
			t.Errorf("providers[%d] = %+v, want %+v", i, resp.Providers[i], want[i])
		}
	}
}

type mockOIDCAuthURLGenerator struct {
	url, state string
	err        error
}

func (m *mockOIDCAuthURLGenerator) GenerateOIDCAuthURL(context.Context) (string, string, error) {
	return m.url, m.state, m.err
}

func TestGenerateOIDCOAuthURL(t *testing.T) {
	t.Run("returns the authorization url and state", func(t *testing.T) {
		router := newTestEngine()
		router.GET("/oauth/oidc/url", GenerateOIDCOAuthURL(&mockOIDCAuthURLGenerator{
			url: "https://id.example.com/authorize?client_id=x", state: "st-1",
		}))

		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/oauth/oidc/url", nil))

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d", w.Code)
		}
		var resp OAuthURLResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.URL != "https://id.example.com/authorize?client_id=x" || resp.State != "st-1" {
			t.Fatalf("response = %+v", resp)
		}
	})

	t.Run("unconfigured provider is 409 oidc_not_configured", func(t *testing.T) {
		router := newTestEngine()
		router.GET("/oauth/oidc/url", GenerateOIDCOAuthURL(&mockOIDCAuthURLGenerator{
			err: service.New(auth.ErrOIDCNotConfigured, "no provider"),
		}))

		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/oauth/oidc/url", nil))

		if w.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", w.Code)
		}
		assertErrorCode(t, w, "oidc_not_configured")
	})
}

type mockOIDCLoginService struct {
	mockAuthServiceForGitHub
	iss string
}

func (m *mockOIDCLoginService) LoginWithOIDC(_ context.Context, _, state, iss string) (*user.User, *auth.JWTTokenPair, error) {
	m.iss = iss
	return m.u, m.tokens, m.err
}

func TestLoginOIDC(t *testing.T) {
	newJWT := func() *auth.JWTTokenPair {
		jwtSvc := auth.NewJWTService("test-access-secret-key-min-32-chars!!", "test-refresh-secret-key-min-32-chars!!", 0, 0)
		pair, _ := jwtSvc.GenerateTokenPair(7, "alice@example.com", "alice", "user", 0)
		return pair
	}

	t.Run("forwards code, state and iss and writes the auth response", func(t *testing.T) {
		mock := &mockOIDCLoginService{mockAuthServiceForGitHub: mockAuthServiceForGitHub{
			u:      &user.User{ID: 7, Email: "alice@example.com", Username: "alice", Role: user.RoleUser},
			tokens: newJWT(),
		}}
		router := newTestEngine()
		router.POST("/oauth/oidc/login", LoginOIDC(mock))

		body, _ := json.Marshal(OIDCLoginRequest{Code: "c", State: "s", Iss: "https://id.example.com"})
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/oauth/oidc/login", bytes.NewBuffer(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
		}
		if mock.iss != "https://id.example.com" {
			t.Fatalf("service received iss %q", mock.iss)
		}
		var resp AuthResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.User.Username != "alice" || resp.Token == "" || resp.RefreshToken == "" {
			t.Fatalf("response = %+v", resp)
		}
	})

	t.Run("missing state is 400", func(t *testing.T) {
		router := newTestEngine()
		router.POST("/oauth/oidc/login", LoginOIDC(&mockOIDCLoginService{}))

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/oauth/oidc/login", bytes.NewBufferString(`{"code":"c"}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest && w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
		}
	})

	t.Run("service errors keep their status and code", func(t *testing.T) {
		for _, tc := range []struct {
			err    error
			status int
			code   string
		}{
			{service.New(auth.ErrInvalidState, "x"), http.StatusUnauthorized, "invalid_state"},
			{service.New(auth.ErrOIDCNotConfigured, "x"), http.StatusConflict, "oidc_not_configured"},
			{service.New(auth.ErrOIDCIDTokenInvalid, "x"), http.StatusUnauthorized, "oidc_id_token_invalid"},
			{service.New(auth.ErrOIDCDiscoveryFailed, "x"), http.StatusBadGateway, "oidc_discovery_failed"},
			{service.New(auth.ErrOIDCUserFetch, "x"), http.StatusBadGateway, "oidc_user_fetch_failed"},
			{errors.New("boom"), http.StatusInternalServerError, "internal"},
		} {
			router := newTestEngine()
			router.POST("/oauth/oidc/login", LoginOIDC(&mockOIDCLoginService{mockAuthServiceForGitHub: mockAuthServiceForGitHub{err: tc.err}}))

			body, _ := json.Marshal(OIDCLoginRequest{Code: "c", State: "s"})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/oauth/oidc/login", bytes.NewBuffer(body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(w, req)

			if w.Code != tc.status {
				t.Errorf("%s: status = %d, want %d (body %s)", tc.code, w.Code, tc.status, w.Body.String())
			}
			assertErrorCode(t, w, tc.code)
		}
	})
}

func assertErrorCode(t *testing.T, w *httptest.ResponseRecorder, code string) {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", w.Body.String(), err)
	}
	if body.Code != code {
		t.Errorf("error code = %q, want %q", body.Code, code)
	}
}
