package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"markpost/internal/service"

	"github.com/golang-jwt/jwt/v5"
)

// fakeOIDCProvider is a minimal OpenID Connect provider for tests: it
// publishes a discovery document and a key set, exchanges codes for tokens
// carrying a really signed RS256 ID token, and serves userinfo. Only the
// HTTP boundary is faked — the service's verification runs against genuine
// JWTs. Every field below `mu` is a knob a test sets to make the provider
// misbehave in one specific way.
type fakeOIDCProvider struct {
	URL string // the issuer, as the configured issuer_url would name it
	key *rsa.PrivateKey

	mu            sync.Mutex
	nonce         string // echoed into the id_token
	subject       string
	userInfo      map[string]any
	tokenStatus   int    // non-200 makes the token endpoint fail
	omitIDToken   bool   // token response without id_token
	idIssuer      string // override of the id_token iss claim
	idAudience    any    // override of the id_token aud claim
	idExpiry      time.Time
	idAlg         string // sign with another algorithm (HS256: key confusion)
	unknownKid    bool   // mint with a kid that is not in the key set
	hideDiscovery bool   // discovery answers 404
	discoveryBody string // served verbatim when non-empty
	userInfoDown  bool
	noUserInfo    bool // discovery without userinfo_endpoint
	tokenCalls    int
	tokenForm     url.Values // the last token request's form
	tokenAuth     string     // the last token request's Authorization header
}

func newFakeOIDCProvider(t *testing.T) *fakeOIDCProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	p := &fakeOIDCProvider{
		key:     key,
		subject: "sub-1234",
		userInfo: map[string]any{
			"sub":                "sub-1234",
			"email":              "alice@example.com",
			"email_verified":     true,
			"name":               "Alice Example",
			"preferred_username": "alice",
			"picture":            "https://id.example.com/alice.png",
		},
		tokenStatus: http.StatusOK,
		idExpiry:    time.Now().Add(time.Hour),
	}
	ts := httptest.NewServer(http.HandlerFunc(p.serveHTTP))
	t.Cleanup(ts.Close)
	p.URL = ts.URL
	return p
}

func (f *fakeOIDCProvider) serveHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		if f.hideDiscovery {
			http.NotFound(w, r)
			return
		}
		if f.discoveryBody != "" {
			_, _ = w.Write([]byte(f.discoveryBody))
			return
		}
		doc := map[string]any{
			"issuer":                 f.URL,
			"authorization_endpoint": f.URL + "/authorize",
			"token_endpoint":         f.URL + "/token",
			"jwks_uri":               f.URL + "/.well-known/jwks.json",
		}
		if !f.noUserInfo {
			doc["userinfo_endpoint"] = f.URL + "/userinfo"
		}
		writeJSON(w, doc)
	case "/.well-known/jwks.json":
		writeJSON(w, jwksDocument{Keys: []jwksKey{{
			Kty: "RSA", Kid: f.kid(), Alg: "RS256",
			N: base64.RawURLEncoding.EncodeToString(f.key.N.Bytes()),
			E: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(f.key.E)).Bytes()),
		}}})
	case "/token":
		f.serveToken(w, r)
	case "/userinfo":
		if f.userInfoDown {
			http.Error(w, "boom", http.StatusBadGateway)
			return
		}
		writeJSON(w, f.userInfo)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeOIDCProvider) kid() string {
	if f.unknownKid {
		return "rotated-away"
	}
	return "key-1"
}

func (f *fakeOIDCProvider) serveToken(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	f.tokenCalls++
	f.tokenForm = r.PostForm
	f.tokenAuth = r.Header.Get("Authorization")
	status, omit, nonce, sub := f.tokenStatus, f.omitIDToken, f.nonce, f.subject
	iss, aud, exp, alg := f.idIssuer, f.idAudience, f.idExpiry, f.idAlg
	f.mu.Unlock()

	if status != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"code is invalid"}`))
		return
	}
	if r.PostForm.Get("code_verifier") == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_request", "code_verifier missing")
		return
	}

	now := time.Now()
	claims := jwt.MapClaims{
		"iss": f.URL,
		"sub": sub,
		"aud": "markpost-client",
		"exp": exp.Unix(),
		"iat": now.Unix(),
		"nbf": now.Unix(),
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	if iss != "" {
		claims["iss"] = iss
	}
	if aud != nil {
		claims["aud"] = aud
	}

	var method jwt.SigningMethod = jwt.SigningMethodRS256
	var key any = f.key
	if alg == "HS256" {
		method = jwt.SigningMethodHS256
		key = f.key.N.Bytes()
	}
	token := jwt.NewWithClaims(method, claims)
	token.Header["kid"] = f.kid()
	signed, err := token.SignedString(key)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	resp := map[string]any{
		"access_token": "fake-access-token",
		"token_type":   "Bearer",
		"expires_in":   3600,
	}
	if !omit {
		resp["id_token"] = signed
	}
	writeJSON(w, resp)
}

func (f *fakeOIDCProvider) set(fn func(*fakeOIDCProvider)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeOIDCProvider) lastTokenRequest() (url.Values, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokenForm, f.tokenAuth
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": desc})
}

// authorize starts a sign-in at the fake provider and returns the state
// together with the nonce the authorization URL carried, which the fake's
// token endpoint must echo into its ID token.
func authorizeAtFake(t *testing.T, svc *Service, fake *fakeOIDCProvider) string {
	t.Helper()
	authURL, state, err := svc.GenerateOIDCAuthURL(context.Background())
	if err != nil {
		t.Fatalf("GenerateOIDCAuthURL: %v", err)
	}
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("parse auth url: %v", err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		t.Fatalf("authorization request must carry an S256 challenge, got %v", q)
	}
	if q.Get("response_type") != "code" {
		t.Fatalf("response_type = %q, want code", q.Get("response_type"))
	}
	if got := q.Get("scope"); !strings.Contains(got, "openid") {
		t.Fatalf("scope = %q, must include openid", got)
	}
	fake.set(func(f *fakeOIDCProvider) { f.nonce = q.Get("nonce") })
	return state
}

func setupOIDCService(t *testing.T, linkByEmail bool) (*Service, *fakeOIDCProvider, func(fn func(*fakeOIDCProvider))) {
	t.Helper()
	fake := newFakeOIDCProvider(t)
	svc, _, _ := setupAuthService(t)
	svc = svc.WithOAuthStateStore(newInMemoryOAuthStateStore()).
		WithOIDC(fake.URL, "markpost-client", "markpost-secret", "https://markpost.test/auth/callback", linkByEmail)
	return svc, fake, fake.set
}

func wantCode(t *testing.T, err error, code *service.ErrCode) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %q, got nil", code.Value)
	}
	se, ok := service.AsError(err)
	if !ok {
		t.Fatalf("expected service error, got %T: %v", err, err)
	}
	if se.Code != code {
		t.Fatalf("expected code %q (HTTP %d), got %q (HTTP %d): %v", code.Value, code.HTTP, se.Code.Value, se.Code.HTTP, err)
	}
}

func TestOIDCProvider_DiscoveryURLs(t *testing.T) {
	cases := map[string][]string{
		"https://id.example.com": {"https://id.example.com/.well-known/openid-configuration"},
		"https://id.example.com/realms/main": {
			"https://id.example.com/realms/main/.well-known/openid-configuration",
			"https://id.example.com/.well-known/openid-configuration/realms/main",
		},
	}
	for issuer, want := range cases {
		got := newOIDCProvider(issuer, "", "", "").discoveryURLs()
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: discoveryURLs = %v, want %v", issuer, got, want)
		}
	}
}

func TestOIDCProvider_Metadata(t *testing.T) {
	t.Run("caches the document and fills the client endpoints once", func(t *testing.T) {
		fake := newFakeOIDCProvider(t)
		p := newOIDCProvider(fake.URL, "cid", "", "https://rp.test/cb")

		for range 2 {
			cfg, err := p.oauthConfig(context.Background())
			if err != nil {
				t.Fatalf("oauthConfig: %v", err)
			}
			if cfg.Endpoint.AuthURL != fake.URL+"/authorize" || cfg.Endpoint.TokenURL != fake.URL+"/token" {
				t.Fatalf("endpoints = %+v", cfg.Endpoint)
			}
		}
		if p.cachedMetadata().UserInfoEndpoint != fake.URL+"/userinfo" {
			t.Fatalf("userinfo endpoint = %q", p.cachedMetadata().UserInfoEndpoint)
		}
	})

	t.Run("issuer mismatch is a discovery failure", func(t *testing.T) {
		fake := newFakeOIDCProvider(t)
		fake.set(func(f *fakeOIDCProvider) {
			f.discoveryBody = `{"issuer":"https://someone-else.example","authorization_endpoint":"x","token_endpoint":"y","jwks_uri":"z"}`
		})
		p := newOIDCProvider(fake.URL, "cid", "", "https://rp.test/cb")
		_, err := p.oauthConfig(context.Background())
		wantCode(t, err, ErrOIDCDiscoveryFailed)
	})

	t.Run("unreachable provider is a discovery failure", func(t *testing.T) {
		p := newOIDCProvider("http://127.0.0.1:1", "cid", "", "https://rp.test/cb")
		_, err := p.oauthConfig(context.Background())
		wantCode(t, err, ErrOIDCDiscoveryFailed)
	})
}

func TestOIDCProvider_VerifyIDToken(t *testing.T) {
	mint := func(t *testing.T, p *oidcProvider, fake *fakeOIDCProvider, mutate func(claims jwt.MapClaims, header map[string]any)) string {
		t.Helper()
		claims := jwt.MapClaims{
			"iss": p.issuer, "sub": fake.subject, "aud": "markpost-client",
			"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(), "nonce": "n-1",
		}
		header := map[string]any{"kid": fake.kid()}
		if mutate != nil {
			mutate(claims, header)
		}
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		for k, v := range header {
			tok.Header[k] = v
		}
		raw, err := tok.SignedString(fake.key)
		if err != nil {
			t.Fatalf("sign: %v", err)
		}
		return raw
	}

	newVerified := func(t *testing.T) (*oidcProvider, *fakeOIDCProvider) {
		fake := newFakeOIDCProvider(t)
		return newOIDCProvider(fake.URL, "markpost-client", "", "https://rp.test/cb"), fake
	}

	t.Run("accepts a token signed with a published key", func(t *testing.T) {
		p, fake := newVerified(t)
		raw := mint(t, p, fake, nil)
		claims, err := p.verifyIDToken(context.Background(), raw, "markpost-client", "n-1")
		if err != nil {
			t.Fatalf("verifyIDToken: %v", err)
		}
		if claims["sub"] != fake.subject {
			t.Fatalf("sub = %v", claims["sub"])
		}
	})

	t.Run("rejects a nonce from another sign-in", func(t *testing.T) {
		p, fake := newVerified(t)
		raw := mint(t, p, fake, nil)
		_, err := p.verifyIDToken(context.Background(), raw, "markpost-client", "n-other")
		wantCode(t, err, ErrOIDCIDTokenInvalid)
	})

	t.Run("rejects another issuer", func(t *testing.T) {
		p, fake := newVerified(t)
		raw := mint(t, p, fake, func(c jwt.MapClaims, _ map[string]any) { c["iss"] = "https://other.example" })
		_, err := p.verifyIDToken(context.Background(), raw, "markpost-client", "n-1")
		wantCode(t, err, ErrOIDCIDTokenInvalid)
	})

	t.Run("rejects another audience", func(t *testing.T) {
		p, fake := newVerified(t)
		raw := mint(t, p, fake, func(c jwt.MapClaims, _ map[string]any) { c["aud"] = "someone-else" })
		_, err := p.verifyIDToken(context.Background(), raw, "markpost-client", "n-1")
		wantCode(t, err, ErrOIDCIDTokenInvalid)
	})

	t.Run("accepts our client id among several audiences", func(t *testing.T) {
		p, fake := newVerified(t)
		raw := mint(t, p, fake, func(c jwt.MapClaims, _ map[string]any) { c["aud"] = []string{"other", "markpost-client"} })
		if _, err := p.verifyIDToken(context.Background(), raw, "markpost-client", "n-1"); err != nil {
			t.Fatalf("verifyIDToken: %v", err)
		}
	})

	t.Run("rejects an expired token", func(t *testing.T) {
		p, fake := newVerified(t)
		raw := mint(t, p, fake, func(c jwt.MapClaims, _ map[string]any) { c["exp"] = time.Now().Add(-time.Minute).Unix() })
		_, err := p.verifyIDToken(context.Background(), raw, "markpost-client", "n-1")
		wantCode(t, err, ErrOIDCIDTokenInvalid)
	})

	t.Run("rejects HS256 signed with the public key (algorithm confusion)", func(t *testing.T) {
		p, fake := newVerified(t)
		claims := jwt.MapClaims{"iss": p.issuer, "sub": fake.subject, "aud": "markpost-client",
			"exp": time.Now().Add(time.Hour).Unix(), "nonce": "n-1"}
		raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(fake.key.N.Bytes())
		if err != nil {
			t.Fatalf("sign: %v", err)
		}
		_, err = p.verifyIDToken(context.Background(), raw, "markpost-client", "n-1")
		wantCode(t, err, ErrOIDCIDTokenInvalid)
	})

	t.Run("rejects a signature by a key outside the published set", func(t *testing.T) {
		p, fake := newVerified(t)
		other, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatalf("generate key: %v", err)
		}
		claims := jwt.MapClaims{"iss": p.issuer, "sub": fake.subject, "aud": "markpost-client",
			"exp": time.Now().Add(time.Hour).Unix(), "nonce": "n-1"}
		raw, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(other)
		if err != nil {
			t.Fatalf("sign: %v", err)
		}
		_, err = p.verifyIDToken(context.Background(), raw, "markpost-client", "n-1")
		wantCode(t, err, ErrOIDCIDTokenInvalid)
	})

	t.Run("resolves a token without kid when the provider publishes one key", func(t *testing.T) {
		p, fake := newVerified(t)
		raw := mint(t, p, fake, func(_ jwt.MapClaims, h map[string]any) { delete(h, "kid") })
		if _, err := p.verifyIDToken(context.Background(), raw, "markpost-client", "n-1"); err != nil {
			t.Fatalf("verifyIDToken: %v", err)
		}
	})

	t.Run("refetches the key set for an unknown kid and then accepts it", func(t *testing.T) {
		p, fake := newVerified(t)
		raw := mint(t, p, fake, nil)
		if _, err := p.verifyIDToken(context.Background(), raw, "markpost-client", "n-1"); err != nil {
			t.Fatalf("prime the key set: %v", err)
		}
		// The provider rotated its key and now publishes a new kid: the
		// cached set must be refreshed rather than trusted.
		fake.set(func(f *fakeOIDCProvider) { f.unknownKid = true })
		raw = mint(t, p, fake, nil)
		p.mu.Lock()
		p.jwksFetched = time.Now().Add(-2 * jwksRefetchInterval)
		p.mu.Unlock()
		if _, err := p.verifyIDToken(context.Background(), raw, "markpost-client", "n-1"); err != nil {
			t.Fatalf("verifyIDToken after rotation: %v", err)
		}
	})

	t.Run("an unknown kid stays rejected right after a fetch", func(t *testing.T) {
		p, fake := newVerified(t)
		raw := mint(t, p, fake, func(_ jwt.MapClaims, h map[string]any) { h["kid"] = "never-published" })
		_, err := p.verifyIDToken(context.Background(), raw, "markpost-client", "n-1")
		wantCode(t, err, ErrOIDCIDTokenInvalid)
	})

	t.Run("a key set without usable keys is a discovery failure", func(t *testing.T) {
		fake := newFakeOIDCProvider(t)
		fake.set(func(f *fakeOIDCProvider) {
			f.discoveryBody = `{"issuer":"` + fake.URL + `","authorization_endpoint":"` + fake.URL + `/authorize","token_endpoint":"` + fake.URL + `/token","jwks_uri":"` + fake.URL + `/not-jwks"}`
		})
		p := newOIDCProvider(fake.URL, "markpost-client", "", "https://rp.test/cb")
		raw := mint(t, p, fake, nil)
		_, err := p.verifyIDToken(context.Background(), raw, "markpost-client", "n-1")
		wantCode(t, err, ErrOIDCDiscoveryFailed)
	})
}

func TestJWKSKey_PublicKey(t *testing.T) {
	fake := newFakeOIDCProvider(t)
	k := jwksKey{
		Kty: "RSA",
		N:   base64.RawURLEncoding.EncodeToString(fake.key.N.Bytes()),
		E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(fake.key.PublicKey.E)).Bytes()),
	}
	pub, err := k.publicKey()
	if err != nil {
		t.Fatalf("publicKey: %v", err)
	}
	rsaPub, ok := pub.(*rsa.PublicKey)
	if !ok {
		t.Fatalf("publicKey = %T, want *rsa.PublicKey", pub)
	}
	if rsaPub.E != fake.key.E {
		t.Fatalf("exponent = %d, want %d", rsaPub.E, fake.key.E)
	}

	if _, err := (jwksKey{Kty: "oct"}).publicKey(); err == nil {
		t.Fatal("a symmetric key must not become a verification key")
	}
	if _, err := (jwksKey{Kty: "EC", Crv: "P-256", X: "!!!", Y: "AAAA"}).publicKey(); err == nil {
		t.Fatal("a malformed EC key must be rejected")
	}
}

func TestOIDCUsername(t *testing.T) {
	cases := map[string]struct {
		preferred, email, subject, want string
	}{
		"preferred username wins":                     {"alice", "alice@example.com", "s", "alice"},
		"falls back to the email local part":          {"", "bob@example.com", "s", "bob"},
		"falls back to the subject":                   {"", "", "8f3a-cc", "user-8f3a-cc"},
		"spaces and symbols become dashes":            {"Jane Doe", "jane@example.com", "s", "Jane-Doe"},
		"collapses runs":                              {"a  //b", "a@example.com", "s", "a-b"},
		"trims edges":                                 {"@alice!", "a@example.com", "s", "alice"},
		"keeps non-latin letters":                     {"张伟", "z@example.com", "s", "张伟"},
		"keeps dots underscores dashes":               {"j.doe_01-x", "j@example.com", "s", "j.doe_01-x"},
		"caps the length":                             {strings.Repeat("a", 100), "a@example.com", "s", strings.Repeat("a", 64)},
		"skips a candidate with no usable characters": {"!!!", "carol@example.com", "s", "carol"},
		"never reduces to nothing":                    {"!!!", "!!!@example.com", "!!", "user"},
	}
	for name, c := range cases {
		if got := oidcUsername(c.preferred, c.email, c.subject); got != c.want {
			t.Errorf("%s: oidcUsername = %q, want %q", name, got, c.want)
		}
	}
}
