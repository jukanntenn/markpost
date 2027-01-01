package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"markpost/internal/service"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/oauth2"
)

// oidcProviderMetadata is the part of a provider's discovery document
// (OpenID Connect Discovery 1.0) that the code flow consumes.
type oidcProviderMetadata struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserInfoEndpoint      string `json:"userinfo_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

// oidcRequestTimeout bounds each call to the provider, so a hung identity
// provider fails the sign-in instead of the request.
const oidcRequestTimeout = 10 * time.Second

// jwksRefetchInterval is how long a fetched key set is trusted before an ID
// token naming an unknown key triggers another fetch. Providers rotate
// signing keys, and the first sign-in after a rotation must not fail for a
// whole cache period — but neither may a stream of bad tokens refetch on
// every one.
const jwksRefetchInterval = 30 * time.Second

// oidcSigningAlgs are the ID-token signing algorithms markpost verifies.
var oidcSigningAlgs = []string{"RS256", "ES256"}

// oidcProvider is a configured OpenID Connect provider: it carries the
// client registration, resolves the provider's endpoints once from the
// issuer's discovery document, and verifies ID tokens against the published
// signing keys. It is created only for a configured provider (a non-empty
// issuer).
type oidcProvider struct {
	issuer string
	// oauth is the shared client configuration; its endpoints are filled in
	// after discovery. Keeping one value matters because oauth2 caches the
	// provider's client-authentication style on it.
	oauth *oauth2.Config

	mu          sync.Mutex
	meta        *oidcProviderMetadata
	keys        map[string]crypto.PublicKey
	jwksFetched time.Time
}

// newOIDCProvider registers a provider. An empty clientSecret makes markpost
// a public client that authenticates with PKCE alone.
func newOIDCProvider(issuer, clientID, clientSecret, redirectURL string) *oidcProvider {
	return &oidcProvider{
		issuer: issuer,
		oauth: &oauth2.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			RedirectURL:  redirectURL,
			Scopes:       []string{"openid", "profile", "email"},
			Endpoint: oauth2.Endpoint{
				AuthStyle: oauth2.AuthStyleAutoDetect,
			},
		},
	}
}

// clientID is the audience an ID token must name.
func (p *oidcProvider) clientID() string {
	return p.oauth.ClientID
}

// cachedMetadata returns the discovery document if one has been resolved
// already (it has, after a successful oauthConfig), or nil.
func (p *oidcProvider) cachedMetadata() *oidcProviderMetadata {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.meta
}

// oauthConfig returns the shared client configuration with the provider's
// endpoints resolved. The endpoints are written under the provider lock so
// concurrent first sign-ins do not race on them.
func (p *oidcProvider) oauthConfig(ctx context.Context) (*oauth2.Config, error) {
	meta, err := p.metadata(ctx)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.oauth.Endpoint.AuthURL = meta.AuthorizationEndpoint
	p.oauth.Endpoint.TokenURL = meta.TokenEndpoint
	return p.oauth, nil
}

// discoveryURLs lists where the discovery document may live for this issuer:
// appended to the issuer first — the form every provider with an issuer path
// serves — then, for an issuer with a path, the RFC 8414 insertion form
// between host and path.
func (p *oidcProvider) discoveryURLs() []string {
	appended := p.issuer + "/.well-known/openid-configuration"
	u, err := url.Parse(p.issuer)
	if err != nil || u.Path == "" || u.Path == "/" {
		return []string{appended}
	}
	inserted := u.Scheme + "://" + u.Host + "/.well-known/openid-configuration" + u.Path
	return []string{appended, inserted}
}

// metadata returns the provider's discovery document, fetching it on first
// use and keeping it for the process lifetime. The document's issuer must
// name the configured issuer: a provider answering for another issuer would
// otherwise mint identities under the wrong namespace.
func (p *oidcProvider) metadata(ctx context.Context) (*oidcProviderMetadata, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.meta != nil {
		return p.meta, nil
	}

	client := oauth2.NewClient(ctx, nil)
	var lastErr error
	for _, u := range p.discoveryURLs() {
		var meta oidcProviderMetadata
		if err := fetchOIDCJSON(ctx, client, u, &meta); err != nil {
			lastErr = err
			continue
		}
		if strings.TrimRight(meta.Issuer, "/") != p.issuer {
			return nil, service.Wrap(ErrOIDCDiscoveryFailed, "oidc discovery issuer mismatch",
				fmt.Errorf("document at %s names issuer %q, configured %q", u, meta.Issuer, p.issuer))
		}
		if meta.AuthorizationEndpoint == "" || meta.TokenEndpoint == "" || meta.JWKSURI == "" {
			return nil, service.Wrap(ErrOIDCDiscoveryFailed, "oidc discovery document is incomplete",
				fmt.Errorf("document at %s lacks authorization_endpoint, token_endpoint or jwks_uri", u))
		}
		p.meta = &meta
		return p.meta, nil
	}
	return nil, service.Wrap(ErrOIDCDiscoveryFailed, "oidc discovery failed", lastErr)
}

// jwksDocument and jwksKey are the RFC 7517 shapes of a provider's key set.
type jwksDocument struct {
	Keys []jwksKey `json:"keys"`
}

type jwksKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Alg string `json:"alg,omitempty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// publicKey materializes the key's JWK members. Only the key types behind
// oidcSigningAlgs are recognized; anything else is skipped rather than
// becoming a verification key.
func (k jwksKey) publicKey() (crypto.PublicKey, error) {
	switch k.Kty {
	case "RSA":
		n, err := decodeBase64URL(k.N)
		if err != nil {
			return nil, fmt.Errorf("rsa n: %w", err)
		}
		e, err := decodeBase64URL(k.E)
		if err != nil {
			return nil, fmt.Errorf("rsa e: %w", err)
		}
		if len(n) == 0 || len(e) == 0 {
			return nil, errors.New("rsa key lacks n or e")
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}, nil
	case "EC":
		var curve elliptic.Curve
		switch k.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return nil, fmt.Errorf("unsupported ec curve %q", k.Crv)
		}
		x, err := decodeBase64URL(k.X)
		if err != nil {
			return nil, fmt.Errorf("ec x: %w", err)
		}
		y, err := decodeBase64URL(k.Y)
		if err != nil {
			return nil, fmt.Errorf("ec y: %w", err)
		}
		return &ecdsa.PublicKey{Curve: curve, X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}, nil
	default:
		return nil, fmt.Errorf("unsupported key type %q", k.Kty)
	}
}

func decodeBase64URL(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

// signingKey resolves the public key an ID token was signed with, by its
// key id. A token without a key id is matched only when the provider
// publishes exactly one key. A key id missing from the cached set fetches
// the set again (once per jwksRefetchInterval) before giving up, which is
// how a key rotation is picked up on the first sign-in after it.
func (p *oidcProvider) signingKey(ctx context.Context, kid string) (crypto.PublicKey, error) {
	meta, err := p.metadata(ctx)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.keys == nil || (kid != "" && p.keys[kid] == nil && time.Since(p.jwksFetched) >= jwksRefetchInterval) {
		if err := p.fetchKeys(ctx, meta.JWKSURI); err != nil {
			return nil, err
		}
	}

	if kid != "" {
		if key, ok := p.keys[kid]; ok {
			return key, nil
		}
		return nil, fmt.Errorf("signing key %q is not in the provider's key set", kid)
	}
	if len(p.keys) == 1 {
		for _, key := range p.keys {
			return key, nil
		}
	}
	return nil, fmt.Errorf("the token names no key id and the provider publishes %d keys", len(p.keys))
}

func (p *oidcProvider) fetchKeys(ctx context.Context, jwksURI string) error {
	var doc jwksDocument
	if err := fetchOIDCJSON(ctx, oauth2.NewClient(ctx, nil), jwksURI, &doc); err != nil {
		return service.Wrap(ErrOIDCDiscoveryFailed, "fetch provider key set failed", err)
	}
	keys := make(map[string]crypto.PublicKey, len(doc.Keys))
	for _, k := range doc.Keys {
		key, err := k.publicKey()
		if err != nil {
			if k.Kty == "RSA" || k.Kty == "EC" {
				return service.Wrap(ErrOIDCDiscoveryFailed, "parse provider key set failed", err)
			}
			continue
		}
		keys[k.Kid] = key
	}
	if len(keys) == 0 {
		return service.Wrap(ErrOIDCDiscoveryFailed, "provider key set is empty", errors.New("no usable keys"))
	}
	p.keys = keys
	p.jwksFetched = time.Now()
	return nil
}

// verifyIDToken checks a raw ID token the way OIDC Core requires of a
// confidential or public client: signature against the provider's published
// key (RS256/ES256 only — never a symmetric algorithm with a public key),
// expiry, issuer equal to the configured one, audience containing our
// client id, and the nonce bound to this sign-in's state.
func (p *oidcProvider) verifyIDToken(ctx context.Context, rawIDToken, clientID, nonce string) (jwt.MapClaims, error) {
	parser := jwt.NewParser(
		jwt.WithValidMethods(oidcSigningAlgs),
		jwt.WithExpirationRequired(),
		jwt.WithIssuer(p.issuer),
		jwt.WithAudience(clientID),
	)
	token, err := parser.Parse(rawIDToken, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return p.signingKey(ctx, kid)
	})
	if err != nil || !token.Valid {
		// A failure to reach the provider's key set is the provider's
		// fault (already classified by signingKey); anything else means
		// the token itself did not verify.
		var se *service.Error
		if errors.As(err, &se) {
			return nil, se
		}
		return nil, service.Wrap(ErrOIDCIDTokenInvalid, "id token verification failed", err)
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return nil, service.New(ErrOIDCIDTokenInvalid, "id token claims are not a map")
	}
	if got, _ := claims["nonce"].(string); got != nonce {
		return nil, service.New(ErrOIDCIDTokenInvalid, "id token nonce mismatch")
	}
	if sub, _ := claims["sub"].(string); sub == "" {
		return nil, service.New(ErrOIDCIDTokenInvalid, "id token carries no subject")
	}
	return claims, nil
}

// fetchOIDCJSON GETs url with a bounded deadline and decodes JSON into
// target. Errors carry the provider's status, never its body, so a
// misbehaving provider cannot put arbitrary text into logs.
func fetchOIDCJSON(ctx context.Context, client *http.Client, url string, target any) error {
	ctx, cancel := context.WithTimeout(ctx, oidcRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("build GET %s: %w", url, err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("GET %s: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("GET %s: status %d", url, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
		return fmt.Errorf("GET %s: decode: %w", url, err)
	}
	return nil
}
