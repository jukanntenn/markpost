package auth

import (
	"context"
	"net/http"
	"testing"

	"golang.org/x/oauth2"
)

func TestService_LoginWithOIDC(t *testing.T) {
	t.Run("not configured", func(t *testing.T) {
		svc, _, _ := setupAuthService(t)
		if svc.OIDCConfigured() {
			t.Fatal("OIDC must be unconfigured without WithOIDC")
		}
		_, _, err := svc.GenerateOIDCAuthURL(context.Background())
		wantCode(t, err, ErrOIDCNotConfigured)
		_, _, err = svc.LoginWithOIDC(context.Background(), "code", "state", "")
		wantCode(t, err, ErrOIDCNotConfigured)
	})

	t.Run("provisions a user on first sign-in and recognizes them after", func(t *testing.T) {
		svc, fake, _ := setupOIDCService(t, true)
		ctx := context.Background()

		u, tokens, err := svc.LoginWithOIDC(ctx, "auth-code", authorizeAtFake(t, svc, fake), fake.URL)
		if err != nil {
			t.Fatalf("LoginWithOIDC: %v", err)
		}
		if u.Username != "alice" || u.Email != "alice@example.com" || u.Name != "Alice Example" {
			t.Fatalf("user = %+v", u)
		}
		if u.OIDCIssuer == nil || *u.OIDCIssuer != fake.URL || u.OIDCSub == nil || *u.OIDCSub != "sub-1234" {
			t.Fatalf("identity not bound: issuer=%v sub=%v", u.OIDCIssuer, u.OIDCSub)
		}
		if u.Password != "" {
			t.Fatal("a provider account must not carry a password")
		}
		if tokens == nil || tokens.AccessToken == "" || tokens.RefreshToken == "" {
			t.Fatal("expected a token pair")
		}

		form, auth := fake.lastTokenRequest()
		if form.Get("code") != "auth-code" || form.Get("code_verifier") == "" || form.Get("redirect_uri") != "https://markpost.test/auth/callback" {
			t.Fatalf("token request = %v", form)
		}
		if auth == "" {
			t.Fatal("a confidential client must send its credentials")
		}

		u2, _, err := svc.LoginWithOIDC(ctx, "auth-code", authorizeAtFake(t, svc, fake), fake.URL)
		if err != nil {
			t.Fatalf("second LoginWithOIDC: %v", err)
		}
		if u2.ID != u.ID {
			t.Fatalf("second sign-in resolved to user %d, want %d", u2.ID, u.ID)
		}
	})

	t.Run("without an echoed issuer", func(t *testing.T) {
		svc, fake, _ := setupOIDCService(t, true)
		if _, _, err := svc.LoginWithOIDC(context.Background(), "code", authorizeAtFake(t, svc, fake), ""); err != nil {
			t.Fatalf("LoginWithOIDC: %v", err)
		}
	})

	t.Run("an echoed issuer from another provider is an invalid state", func(t *testing.T) {
		svc, fake, _ := setupOIDCService(t, true)
		_, _, err := svc.LoginWithOIDC(context.Background(), "code", authorizeAtFake(t, svc, fake), "https://other.example")
		wantCode(t, err, ErrInvalidState)
	})

	t.Run("a disabled user cannot sign in", func(t *testing.T) {
		svc, fake, _ := setupOIDCService(t, true)
		ctx := context.Background()
		u, _, _ := svc.LoginWithOIDC(ctx, "code", authorizeAtFake(t, svc, fake), fake.URL)
		if err := svc.users.SetActive(ctx, u.ID, false); err != nil {
			t.Fatalf("disable user: %v", err)
		}
		_, _, err := svc.LoginWithOIDC(ctx, "code", authorizeAtFake(t, svc, fake), fake.URL)
		wantCode(t, err, ErrUserDisabled)
	})
}

func TestService_LoginWithOIDC_StateBinding(t *testing.T) {
	t.Run("a GitHub state cannot be redeemed at the OIDC endpoint", func(t *testing.T) {
		svc, fake, _ := setupOIDCService(t, true)
		svc.oauth = githubConfigFor(fake.URL)
		githubState := oauthStateForTest(t, svc)

		_, _, err := svc.LoginWithOIDC(context.Background(), "code", githubState, "")
		wantCode(t, err, ErrInvalidState)
		if fake.tokenCalls != 0 {
			t.Fatal("a cross-provider state must be rejected before any call to the provider")
		}
	})

	t.Run("an OIDC state cannot be redeemed at the GitHub endpoint", func(t *testing.T) {
		svc, fake, _ := setupOIDCService(t, true)
		svc.oauth = githubConfigFor(fake.URL)
		oidcState := authorizeAtFake(t, svc, fake)

		_, _, err := svc.LoginWithGitHub(context.Background(), "code", oidcState)
		wantCode(t, err, ErrInvalidState)
	})

	t.Run("state is one-time", func(t *testing.T) {
		svc, fake, _ := setupOIDCService(t, true)
		state := authorizeAtFake(t, svc, fake)
		if _, _, err := svc.LoginWithOIDC(context.Background(), "code", state, fake.URL); err != nil {
			t.Fatalf("first sign-in: %v", err)
		}
		_, _, err := svc.LoginWithOIDC(context.Background(), "code", state, fake.URL)
		wantCode(t, err, ErrInvalidState)
	})

	t.Run("missing code or state", func(t *testing.T) {
		svc, _, _ := setupOIDCService(t, true)
		_, _, err := svc.LoginWithOIDC(context.Background(), "", "state", "")
		wantCode(t, err, ErrMissingCode)
		_, _, err = svc.LoginWithOIDC(context.Background(), "code", "", "")
		wantCode(t, err, ErrMissingState)
	})
}

func TestService_LoginWithOIDC_ProviderFaults(t *testing.T) {
	t.Run("token endpoint rejects the code", func(t *testing.T) {
		svc, fake, set := setupOIDCService(t, true)
		set(func(f *fakeOIDCProvider) { f.tokenStatus = http.StatusBadRequest })
		_, _, err := svc.LoginWithOIDC(context.Background(), "code", authorizeAtFake(t, svc, fake), fake.URL)
		wantCode(t, err, ErrOAuthExchangeFailed)
	})

	t.Run("token response without an id_token", func(t *testing.T) {
		svc, fake, set := setupOIDCService(t, true)
		set(func(f *fakeOIDCProvider) { f.omitIDToken = true })
		_, _, err := svc.LoginWithOIDC(context.Background(), "code", authorizeAtFake(t, svc, fake), fake.URL)
		wantCode(t, err, ErrOIDCIDTokenInvalid)
	})

	t.Run("id_token for another audience", func(t *testing.T) {
		svc, fake, set := setupOIDCService(t, true)
		set(func(f *fakeOIDCProvider) { f.idAudience = "another-app" })
		_, _, err := svc.LoginWithOIDC(context.Background(), "code", authorizeAtFake(t, svc, fake), fake.URL)
		wantCode(t, err, ErrOIDCIDTokenInvalid)
	})

	t.Run("id_token minted for another nonce", func(t *testing.T) {
		svc, fake, _ := setupOIDCService(t, true)
		state := authorizeAtFake(t, svc, fake)
		fake.set(func(f *fakeOIDCProvider) { f.nonce = "replayed" })
		_, _, err := svc.LoginWithOIDC(context.Background(), "code", state, fake.URL)
		wantCode(t, err, ErrOIDCIDTokenInvalid)
	})

	t.Run("userinfo down", func(t *testing.T) {
		svc, fake, set := setupOIDCService(t, true)
		set(func(f *fakeOIDCProvider) { f.userInfoDown = true })
		_, _, err := svc.LoginWithOIDC(context.Background(), "code", authorizeAtFake(t, svc, fake), fake.URL)
		wantCode(t, err, ErrOIDCUserFetch)
	})

	t.Run("userinfo subject differs from the id_token", func(t *testing.T) {
		svc, fake, set := setupOIDCService(t, true)
		set(func(f *fakeOIDCProvider) { f.userInfo = map[string]any{"sub": "someone-else"} })
		_, _, err := svc.LoginWithOIDC(context.Background(), "code", authorizeAtFake(t, svc, fake), fake.URL)
		wantCode(t, err, ErrOIDCUserFetch)
	})

	t.Run("a provider without userinfo_endpoint relies on the id_token", func(t *testing.T) {
		svc, fake, set := setupOIDCService(t, true)
		set(func(f *fakeOIDCProvider) { f.noUserInfo = true })
		u, _, err := svc.LoginWithOIDC(context.Background(), "code", authorizeAtFake(t, svc, fake), fake.URL)
		if err != nil {
			t.Fatalf("LoginWithOIDC: %v", err)
		}
		if u.Email != "" || u.Username != "user-sub-1234" {
			t.Fatalf("identity = %+v, want it built from the bare id_token claims", u)
		}
	})
}

func TestService_LoginWithOIDC_AccountMapping(t *testing.T) {
	t.Run("adopts a local account by verified email and binds the identity", func(t *testing.T) {
		svc, fake, _ := setupOIDCService(t, true)
		ctx := context.Background()
		local, err := svc.users.Create(ctx, "alice@example.com", "alice", "hunter22!")
		if err != nil {
			t.Fatalf("create local user: %v", err)
		}

		u, _, err := svc.LoginWithOIDC(ctx, "code", authorizeAtFake(t, svc, fake), fake.URL)
		if err != nil {
			t.Fatalf("LoginWithOIDC: %v", err)
		}
		if u.ID != local.ID {
			t.Fatalf("sign-in created user %d instead of adopting %d", u.ID, local.ID)
		}
		if u.OIDCSub == nil || *u.OIDCSub != "sub-1234" {
			t.Fatalf("identity not bound to the local account: %+v", u)
		}
		if u.Password == "" {
			t.Fatal("adopting an account must keep its password")
		}
	})

	t.Run("never adopts by an email the provider did not verify", func(t *testing.T) {
		svc, fake, set := setupOIDCService(t, true)
		ctx := context.Background()
		local, _ := svc.users.Create(ctx, "alice@example.com", "alice", "hunter22!")
		set(func(f *fakeOIDCProvider) { f.userInfo["email_verified"] = false })

		u, _, err := svc.LoginWithOIDC(ctx, "code", authorizeAtFake(t, svc, fake), fake.URL)
		if err != nil {
			t.Fatalf("LoginWithOIDC: %v", err)
		}
		if u.ID == local.ID || local.OIDCSub != nil {
			t.Fatalf("an unverified email adopted account %d", local.ID)
		}
		if u.Email != "" {
			t.Fatalf("the new account carries the contested email %q", u.Email)
		}
		if u.Username != "alice-2" {
			t.Fatalf("username = %q, want the suffixed form", u.Username)
		}
	})

	t.Run("link_by_email off keeps provider accounts separate", func(t *testing.T) {
		svc, fake, _ := setupOIDCService(t, false)
		ctx := context.Background()
		local, _ := svc.users.Create(ctx, "alice@example.com", "alice", "hunter22!")

		u, _, err := svc.LoginWithOIDC(ctx, "code", authorizeAtFake(t, svc, fake), fake.URL)
		if err != nil {
			t.Fatalf("LoginWithOIDC: %v", err)
		}
		if u.ID == local.ID {
			t.Fatal("link_by_email=false must not adopt a local account")
		}
	})

	t.Run("an email bound to another provider identity is not re-bound", func(t *testing.T) {
		svc, fake, set := setupOIDCService(t, true)
		ctx := context.Background()
		first, _, err := svc.LoginWithOIDC(ctx, "code", authorizeAtFake(t, svc, fake), fake.URL)
		if err != nil {
			t.Fatalf("first sign-in: %v", err)
		}
		// The same email now arrives under a different subject — the
		// identity moved, the email stayed: that is not the same user.
		set(func(f *fakeOIDCProvider) { f.subject = "sub-5678"; f.userInfo["sub"] = "sub-5678" })

		second, _, err := svc.LoginWithOIDC(ctx, "code", authorizeAtFake(t, svc, fake), fake.URL)
		if err != nil {
			t.Fatalf("second sign-in: %v", err)
		}
		if second.ID == first.ID || *first.OIDCSub != "sub-1234" {
			t.Fatalf("second identity re-bound account %d", first.ID)
		}
		if second.Email != "" {
			t.Fatalf("second account carries the contested email %q", second.Email)
		}
	})

	t.Run("a non-ASCII preferred username survives", func(t *testing.T) {
		svc, fake, set := setupOIDCService(t, true)
		set(func(f *fakeOIDCProvider) { f.userInfo["preferred_username"] = "张伟" })
		u, _, err := svc.LoginWithOIDC(context.Background(), "code", authorizeAtFake(t, svc, fake), fake.URL)
		if err != nil {
			t.Fatalf("LoginWithOIDC: %v", err)
		}
		if u.Username != "张伟" {
			t.Fatalf("username = %q", u.Username)
		}
	})
}

// githubConfigFor gives the service a GitHub client whose endpoints point
// at the fake provider, so a GitHub state can be minted for cross-provider
// tests without any GitHub traffic.
func githubConfigFor(baseURL string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     "github-client",
		ClientSecret: "github-secret",
		RedirectURL:  "https://markpost.test/auth/callback",
		Scopes:       []string{"user:email"},
		Endpoint: oauth2.Endpoint{
			AuthURL:  baseURL + "/login/oauth/authorize",
			TokenURL: baseURL + "/login/oauth/access_token",
		},
	}
}
