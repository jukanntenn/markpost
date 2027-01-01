# OpenID Connect sign-in

English | [中文](oidc.zh.md)

Sign in to markpost through an OpenID Connect provider — Pocket ID, Authentik, Keycloak — with the provider's own credentials (for Pocket ID, a passkey). This page covers enabling the provider, what markpost verifies, and how a provider identity becomes a markpost account. The shared redirect mechanics (state, PKCE, the callback page) belong to [auth.md](auth.md); this page owns what OpenID Connect adds.

## Enable the provider

Register markpost as a client at the provider with the callback URL `{public_url}/auth/callback`, then set three keys together in `[oauth.oidc]`: `issuer_url`, `client_id`, and `redirect_url` ([config.example.toml](../backend/config.example.toml) documents every key). markpost reads the provider's endpoints from `{issuer_url}/.well-known/openid-configuration` on the first sign-in, and keeps the document for the process lifetime; a provider that is down at startup does not block boot. The sign-in button reads `provider_name`; without it the page shows a generic OpenID Connect label. An empty `client_secret` makes markpost a public client that authenticates with PKCE alone.

Two provider-side settings decide whether anyone gets past the button: the client must allow the users who should sign in (Pocket ID clients start with no allowed group), and `scope=openid profile email` must be granted.

## What markpost verifies

The backend completes the code flow itself; the browser only carries the redirect. For every sign-in it checks:

- **The state** was issued by this instance for this provider and is consumed once; a GitHub state cannot finish an OpenID Connect callback or the reverse.
- **The issuer**: the ID token's `iss` claim must equal the configured `issuer_url`. When the provider echoes an `iss` parameter into the callback (RFC 9207), it must name the same issuer; a foreign one is refused before the code is exchanged.
- **The ID token signature** against the provider's published key set (RS256 and ES256 only; the set is refetched when a token names an unknown key, so a key rotation is picked up on the next sign-in), its expiry, and that `aud` contains the client id.
- **The nonce** bound to this sign-in's state, so a token from one sign-in cannot replay into another.
- **The userinfo subject** equals the ID token's `sub` when the provider publishes a userinfo endpoint.

A token that fails any check returns 401 `oidc_id_token_invalid`; an unreachable provider returns 502 `oidc_discovery_failed` and never blocks password sign-in.

The discovery document is cached once fetched, so a provider that goes down later is not detected by markpost: the browser is sent to the provider and shows the browser's own unreachable-page error. Once the provider is back, the next sign-in works without restarting markpost.

## Account mapping

The identity is the `(issuer, subject)` pair; `sub` is opaque and stable, usernames are not. The first sign-in for an identity resolves the account in this order:

1. The account already bound to that pair — every later sign-in.
2. With `link_by_email` on (the default), an existing account holding the same email — only when the provider reports `email_verified: true`. An account bound to a different provider identity is never re-bound; the email moved, the identity did not.
3. Otherwise a new account: the username is `preferred_username`, else the email's local part, else `user-<sub>`, reduced to letters, digits, and `. _ -`; a username held by an unrelated account gets a `-2`, `-3` suffix, and an email held by another account is left off rather than failing the sign-in.

Pocket ID reports `email_verified: false` until its `EMAILS_VERIFIED` setting or the per-user flag says otherwise, so with Pocket ID defaults a provider account and a password account with the same email stay separate. Provider accounts carry no password; a password set from the settings page later keeps both sign-in methods available. The VIP grant strategy is a GitHub-login reward and does not apply.

## Logging out

Logout ends the markpost session only. The provider's session stays, so the next sign-in completes without a passkey; a shared sign-in provider serves other applications, and markpost does not end it on their behalf.

## Error handling matrix

| Failure                                                                                         | HTTP / error code                        | User-visible behavior                                          |
| ----------------------------------------------------------------------------------------------- | ---------------------------------------- | -------------------------------------------------------------- |
| Provider unreachable before its document is cached (first sign-in after boot), or at token time | 502 `oidc_discovery_failed`              | "Could not reach the sign-in provider" message → `/login`      |
| Token endpoint rejects the code                                                                 | 401 `oauth_exchange_failed`              | "Authorization failed" message → `/login`                      |
| Callback `iss` names another issuer                                                             | 401 `invalid_state`                      | "Sign-in session expired" → `/login`                           |
| ID token fails verification (issuer, audience, nonce, signature, expiry)                        | 401 `oidc_id_token_invalid`              | "The sign-in provider returned an invalid identity" → `/login` |
| Userinfo unreachable or names another subject                                                   | 502 `oidc_user_fetch_failed`             | "Could not retrieve your account information" → `/login`       |
| User declines consent at the provider                                                           | provider redirects `error=access_denied` | quiet `/login`, no message                                     |
| Provider disabled the account in markpost                                                       | 403 `user_disabled`                      | "This account has been disabled" → `/login`                    |
| Provider not configured                                                                         | 409 `oidc_not_configured`                | never reached from the page: the button is not rendered        |

## References

- [auth.md](auth.md) — state, PKCE, the callback page, the shared error contract
- [api.md](api.md) — the `/oauth/*` routes
- [frontend.md](frontend.md) — the login page and callback route
