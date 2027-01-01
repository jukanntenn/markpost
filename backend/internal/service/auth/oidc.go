package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"markpost/internal/domain"
	"markpost/internal/domain/user"
	"markpost/internal/service"
	"markpost/pkg/utils"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/oauth2"
)

// oidcExchangeTimeout bounds the whole server-side exchange — discovery,
// token, userinfo, key set — so a slow provider cannot pin a request.
const oidcExchangeTimeout = 30 * time.Second

// oidcUsernameMaxRunes caps a username derived from provider claims.
const oidcUsernameMaxRunes = 64

// GenerateOIDCAuthURL builds the provider's authorization URL with a PKCE
// challenge and a nonce, stores state → {verifier, nonce, provider} for
// one-time consumption, and returns (url, state). The request carries the
// configured issuer (RFC 9207) so the callback comes back tagged with the
// provider that issued it.
func (s *Service) GenerateOIDCAuthURL(ctx context.Context) (url, state string, err error) {
	if s.oidc == nil {
		return "", "", service.New(ErrOIDCNotConfigured, "no OpenID Connect provider is configured")
	}
	cfg, err := s.oidc.oauthConfig(ctx)
	if err != nil {
		return "", "", err
	}

	if state, err = utils.GenerateState(); err != nil {
		return "", "", service.Wrap(service.ErrInternal, "failed to generate state", err)
	}
	nonce, err := utils.GenerateState()
	if err != nil {
		return "", "", service.Wrap(service.ErrInternal, "failed to generate nonce", err)
	}

	verifier := oauth2.GenerateVerifier()
	authURL := cfg.AuthCodeURL(state,
		oauth2.S256ChallengeOption(verifier),
		oauth2.SetAuthURLParam("nonce", nonce),
		oauth2.SetAuthURLParam("iss", s.oidc.issuer),
	)

	s.stateStore.Save(state, oauthStateEntry{
		Verifier:  verifier,
		Nonce:     nonce,
		Provider:  providerOIDC,
		CreatedAt: time.Now(),
	}, oauthStateTTL)
	return authURL, state, nil
}

// LoginWithOIDC completes the OpenID Connect code flow: consumes the state
// (one-time, bound to this provider), exchanges the code with the PKCE
// verifier, verifies the ID token against the provider's published keys
// (issuer, audience, nonce), reads the userinfo claims, maps the identity to
// a user, and issues a token pair. iss is the issuer the provider echoed
// into the callback, when it sent one; it must name our provider.
func (s *Service) LoginWithOIDC(ctx context.Context, code, state, iss string) (*user.User, *JWTTokenPair, error) {
	u, pair, err := s.loginWithOIDC(ctx, code, state, iss)
	if err != nil {
		s.metrics.IncLoginFailure(ctx)
		return nil, nil, err
	}
	s.metrics.IncLoginSuccess(ctx)
	return u, pair, nil
}

func (s *Service) loginWithOIDC(ctx context.Context, code, state, iss string) (*user.User, *JWTTokenPair, error) {
	if s.oidc == nil {
		return nil, nil, service.New(ErrOIDCNotConfigured, "no OpenID Connect provider is configured")
	}
	if state == "" {
		return nil, nil, service.New(ErrMissingState, "state is required")
	}
	if code == "" {
		return nil, nil, service.New(ErrMissingCode, "code is required")
	}

	entry, ok := s.consumeState(state, providerOIDC)
	if !ok {
		return nil, nil, service.New(ErrInvalidState, "state is invalid, expired, or already used")
	}
	if iss != "" && strings.TrimRight(iss, "/") != s.oidc.issuer {
		return nil, nil, service.Wrap(ErrInvalidState, "callback issuer does not match the provider",
			fmt.Errorf("iss %q", iss))
	}

	ctx, cancel := context.WithTimeout(ctx, oidcExchangeTimeout)
	defer cancel()

	cfg, err := s.oidc.oauthConfig(ctx)
	if err != nil {
		return nil, nil, err
	}

	token, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(entry.Verifier))
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) {
			slog.WarnContext(ctx, "oidc token exchange rejected", "error", re.ErrorCode, "status", re.Response.StatusCode)
		}
		return nil, nil, service.Wrap(ErrOAuthExchangeFailed, "oauth exchange failed", err)
	}

	rawIDToken, _ := token.Extra("id_token").(string)
	if rawIDToken == "" {
		return nil, nil, service.New(ErrOIDCIDTokenInvalid, "token response carries no id_token")
	}
	idClaims, err := s.oidc.verifyIDToken(ctx, rawIDToken, s.oidc.clientID(), entry.Nonce)
	if err != nil {
		return nil, nil, err
	}

	identity, err := s.identityFromClaims(ctx, cfg, token, idClaims)
	if err != nil {
		return nil, nil, err
	}

	u, err := s.resolveOIDCUser(ctx, identity)
	if err != nil {
		return nil, nil, err
	}
	return s.completeLogin(ctx, u)
}

// identityFromClaims turns the verified ID token claims, enriched by the
// userinfo endpoint, into the identity record. The ID token is the
// authenticated assertion; userinfo (when the provider publishes one)
// overrides its claims and must agree on the subject — the access token and
// the ID token describe the same end-user or the provider is misbehaving.
func (s *Service) identityFromClaims(ctx context.Context, cfg *oauth2.Config, token *oauth2.Token, idClaims jwt.MapClaims) (*user.OIDCIdentity, error) {
	subject, _ := idClaims["sub"].(string)
	claims := jwt.MapClaims{}
	for k, v := range idClaims {
		claims[k] = v
	}

	meta := s.oidc.cachedMetadata()
	if meta != nil && meta.UserInfoEndpoint != "" {
		var userInfo jwt.MapClaims
		client := cfg.Client(ctx, token)
		if err := fetchOIDCJSON(ctx, client, meta.UserInfoEndpoint, &userInfo); err != nil {
			return nil, service.Wrap(ErrOIDCUserFetch, "userinfo fetch failed", err)
		}
		if sub, _ := userInfo["sub"].(string); sub != subject {
			return nil, service.Wrap(ErrOIDCUserFetch, "userinfo subject differs from the id token",
				fmt.Errorf("userinfo sub %q", sub))
		}
		for k, v := range userInfo {
			claims[k] = v
		}
	}

	email, _ := claims["email"].(string)
	emailVerified, _ := claims["email_verified"].(bool)
	name, _ := claims["name"].(string)
	picture, _ := claims["picture"].(string)
	preferred, _ := claims["preferred_username"].(string)

	return &user.OIDCIdentity{
		Issuer:        s.oidc.issuer,
		Subject:       subject,
		Email:         strings.TrimSpace(email),
		EmailVerified: emailVerified,
		Username:      oidcUsername(preferred, email, subject),
		Name:          strings.TrimSpace(name),
		AvatarURL:     strings.TrimSpace(picture),
	}, nil
}

// oidcUsername picks the local username for a new provider account: the
// provider's preferred_username, else the email's local part, else a
// subject-derived placeholder — each reduced to the characters a markpost
// username is shown with (letters and digits in any script, plus . _ -). A
// candidate that reduces to nothing is skipped, so the result is never empty.
func oidcUsername(preferred, email, subject string) string {
	local, _, _ := strings.Cut(email, "@")
	for _, candidate := range []string{preferred, local, "user-" + subject} {
		if name := sanitizeUsername(candidate); name != "" {
			return name
		}
	}
	return "user"
}

func sanitizeUsername(s string) string {
	var b strings.Builder
	count := 0
	lastDash := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
			lastDash = r == '-'
			count++
		} else if !lastDash {
			b.WriteRune('-')
			lastDash = true
			count++
		}
		if count >= oidcUsernameMaxRunes {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

// resolveOIDCUser maps a verified identity to a local user:
//
//  1. the account already bound to (issuer, subject) — every later sign-in;
//  2. with link_by_email on, an existing account holding the same email,
//     and only when the provider reports that email as verified — the
//     account-takeover guard. An account bound to another provider identity
//     is never re-bound: the email moved, the identity did not;
//  3. otherwise a fresh account.
func (s *Service) resolveOIDCUser(ctx context.Context, identity *user.OIDCIdentity) (*user.User, error) {
	u, err := s.users.GetByOIDCSubject(ctx, identity.Issuer, identity.Subject)
	if err == nil {
		return u, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return nil, service.Wrap(service.ErrInternal, "look up user by provider identity failed", err)
	}

	if s.oidcLinkByEmail && identity.Email != "" && identity.EmailVerified {
		byEmail, err := s.users.GetByEmail(ctx, identity.Email)
		switch {
		case err == nil && byEmail.OIDCSub == nil:
			if err := s.users.LinkOIDCSubject(ctx, byEmail.ID, identity); err != nil {
				return nil, service.Wrap(service.ErrInternal, "link provider identity failed", err)
			}
			slog.InfoContext(ctx, "oidc sign-in linked an existing account by verified email",
				"user_id", byEmail.ID, "oidc_issuer", identity.Issuer, "oidc_sub", identity.Subject)
			return s.users.GetByID(ctx, byEmail.ID)
		case err == nil:
			slog.WarnContext(ctx, "oidc sign-in: email belongs to an account bound to another provider identity; provisioning a separate account",
				"user_id", byEmail.ID, "oidc_issuer", identity.Issuer, "oidc_sub", identity.Subject)
		case !errors.Is(err, domain.ErrNotFound):
			return nil, service.Wrap(service.ErrInternal, "look up user by email failed", err)
		}
	}

	u, err = s.users.CreateFromOIDC(ctx, identity)
	if err != nil {
		return nil, service.Wrap(service.ErrInternal, "create user failed", err)
	}
	slog.InfoContext(ctx, "oidc sign-in provisioned a user",
		"user_id", u.ID, "oidc_issuer", identity.Issuer, "oidc_sub", identity.Subject)
	return u, nil
}

// consumeState consumes the one-time state entry and checks it belongs to
// the provider completing the sign-in. Both providers share one callback
// route; binding the provider server-side is what stops a state minted for
// one from being redeemed at the other (OIDC Core 1.0 §15.6.2, mix-up
// mitigation).
func (s *Service) consumeState(state, provider string) (oauthStateEntry, bool) {
	entry, ok := s.stateStore.Consume(state)
	if !ok || entry.Provider != provider {
		return oauthStateEntry{}, false
	}
	return entry, true
}
