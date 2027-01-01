# Authentication

English | [中文](auth.zh.md)

This page defines markpost's end-to-end authentication: dual JWTs, token-version invalidation, refresh-token rotation with reuse detection, the GitHub OAuth and OpenID Connect same-page redirect flows, password login and lockout, session management, post-key rotation, and logout. Frontend token storage and automatic refresh belong to [frontend.md](frontend.md); the API error body shape belongs to [errors.md](errors.md).

## JWT (HS256 dual tokens)

### Overview

| Token type | Purpose                           | Signing key                         | Default lifetime | Transport                       |
| ---------- | --------------------------------- | ----------------------------------- | ---------------- | ------------------------------- |
| Access     | Authenticating API requests       | `jwt.access_signing_key` (its own)  | 24h              | `Authorization: Bearer <token>` |
| Refresh    | Exchanging for a new access token | `jwt.refresh_signing_key` (its own) | 720h (30 days)   | Request-body field              |

The two tokens are signed with independent HMAC keys and never cross: an access token fails refresh validation and a refresh token fails access validation.

### Claims

Access tokens carry `user_id`, `email`, `username`, `role`, and `tv` (the user's `token_version` at issuance), plus the registered `exp`, `iat`, and `nbf` claims. Refresh tokens carry `user_id`, `role`, and `tv`, plus `exp`, `iat`, and a random `jti` (JWT ID). The `jti` is 16 random bytes hex-encoded so that two token pairs issued in the same second for the same user hash to distinct values — one-time rotation relies on the `token_hash` unique constraint.

### Security hardening

- Parsing pins HS256 with `jwt.WithValidMethods`, defeating `alg:none` and algorithm-confusion attacks.
- Parsing requires an `exp` claim with `jwt.WithExpirationRequired`; a token without one is rejected.
- Both signing keys are required configuration fields. [`backend/config.example.toml`](../backend/config.example.toml) documents generating long random values (at least 32 characters) and using a different key for each token type.

### Access token blacklist

Logout stores the SHA-256 hash of the access token in `token_blacklist` with a TTL equal to the token's remaining lifetime. `AuthWithBlacklist` checks the hash on every request and rejects a blacklisted token with 401 `invalid_token`. Entries lapse with the token and the periodic cleanup deletes expired rows, so the combination of a 24h access token and the blacklist avoids server-side sessions.

## Token-version invalidation

`users.token_version` (bigint, default 0) is the single invalidation primitive, embedded in both tokens as the `tv` claim. On every request `AuthWithBlacklist` reloads the user row and rejects the request when the user does not exist (401 `invalid_token`), is inactive (403 `user_disabled`), or the token's `tv` differs from the current `token_version` (401 `invalid_token`). Refresh rejects a `tv` mismatch with 401 `invalid_token` and revokes the presented refresh token.

`token_version` is bumped by a password change, an admin password reset, an admin role change, disabling a user, and an admin force sign-out (which also revokes all refresh tokens). Re-enabling a user does not bump it, because the tokens already died on disable. Changing a password also revokes all refresh tokens and returns a fresh token pair, so the client continues without re-authenticating.

## Refresh token rotation and reuse detection

### Single-use rotation

1. Hash the presented token and look up a live row (`revoked = false`).
2. If the row is expired, revoke it and reject with 401 `invalid_token`.
3. Load the user and verify the token's `tv` matches the user's `token_version`; a mismatch revokes the token and rejects with 401 `invalid_token`.
4. Soft-revoke the consumed token, then issue and persist a new access + refresh pair. Issuing the pair runs the same login completion as password login, so an inactive user is rejected with 403 `user_disabled` and the new refresh row is stored as a hash.

### Soft-marker revocation

| Column       | Type        | Default | Meaning                                                |
| ------------ | ----------- | ------- | ------------------------------------------------------ |
| `revoked`    | bool        | false   | true marks the token revoked (reuse detection)         |
| `revoked_at` | timestamptz | NULL    | when the revocation happened (drives the grace window) |

Revocation writes `revoked = true` and stamps `revoked_at` in place of a physical delete, so the row survives for reuse detection. A revoked row with a NULL `revoked_at` takes the strict reuse path. Expired rows are reclaimed by the periodic cleanup regardless of revocation state.

### Reuse detection

A refresh token that is already revoked is a replay. Within the 30-second rotation grace window (`refreshGraceWindow`, a constant in the auth service) the replay is rejected with 401 `invalid_token` but leaves the user's other refresh tokens intact, and is logged at info with the token hash. Past the window — or when `revoked_at` is NULL — the token is treated as stolen: every refresh token of the user is revoked and the request is rejected with 401 `invalid_token`, logged as a theft warning at warn. A token hash that matches no row is ordinary invalidity (401 `invalid_token`).

Every replay, inside or outside the window, is detected and rejected; an in-window replay mints nothing, so it yields no credential. The grace window exists because a tab can die between the server-side rotation and its localStorage persist, and the shared localStorage would otherwise make the next replay look like theft and log the user out everywhere ([grace-window RFC](../.agents/rfcs/implemented/feature/2026-09-03-refresh-token-rotation-grace-window.md)).

### Query rules

- `GetRefreshToken`: `token_hash = ? AND revoked = false` (live tokens only).
- `IsRefreshTokenRevoked`: `token_hash = ? AND revoked = true`.
- `GetRevokedRefreshToken`: `token_hash = ? AND revoked = true` (reads `user_id` and `revoked_at`).
- `RevokeRefreshToken`, `RevokeAllByUserID`, `RevokeRefreshTokenByID`: soft-revoke (`revoked = true`, `revoked_at = now()`); the by-ID variant is scoped to the owner when a user id is given and returns not-found when no active row matches.
- `ListByUserID`: all refresh tokens of the user, newest first (the session listing).

## OAuth (GitHub): same-page redirect

### Interaction model

Login uses a same-page redirect, not a popup: the browser navigates to GitHub's authorization page and returns to `/auth/callback` in the same page session. There is no second window and no cross-window messaging, the failure branch renders in the same context, and standard browser navigation works on mobile. The cost is a full-page navigation, imperceptible for an infrequent login.

### Complete flow

1. The user clicks GitHub login; the frontend calls `GET /api/v1/oauth/url`.
2. The backend generates a 20-byte random state (base64url) and a PKCE verifier, stores `state → {Verifier, CreatedAt}` in ristretto with a 10-minute TTL, builds the GitHub authorization URL with the S256 challenge, and returns `{ url, state }`.
3. The frontend stores the expected state in `sessionStorage` and navigates the page to the returned URL.
4. The user signs in and authorizes on GitHub.
5. GitHub redirects to `/auth/callback` with `code` and `state`, or with `error` when the user denies authorization.
6. The callback page compares the returned state with the stored one, clears the stored value, and posts `{ code, state }` to `POST /api/v1/oauth/login`; any failure navigates back to `/login`.
7. The backend consumes the state (one-time lookup), exchanges the code with the stored verifier, fetches the GitHub profile and emails, finds or creates the user, and issues a token pair.
8. The frontend stores the token pair and user and navigates to the dashboard.

When the runtime setting enables the GitHub-login VIP grant strategy, every GitHub login idempotently sets `vip = true` on the user; a failed setting read skips the grant and never blocks login ([VIP grant RFC](../.agents/rfcs/implemented/feature/2026-08-23-github-login-vip-grant-strategy.md)).

### State validation and PKCE

| Layer                     | Storage         | Duty                                                                                                      |
| ------------------------- | --------------- | --------------------------------------------------------------------------------------------------------- |
| Backend (primary defense) | ristretto cache | stores the state with the verifier at generation; `/oauth/login` validates the match and consumes it once |
| Frontend (second check)   | sessionStorage  | stores the state returned by `/oauth/url`; compares it in the callback                                    |

The state entry holds the verifier, its creation time, and the provider that issued it (plus a nonce for [OpenID Connect](oidc.md)), so a state can only be completed at the provider that issued it. The oauth2 library neither validates state nor enforces PKCE — both are application responsibilities. PKCE is layered on state: the verifier never leaves the server (it is stored beside the state, not in the URL), the authorization URL carries the S256 challenge, and the exchange sends the verifier so GitHub checks `SHA256(verifier) === challenge`. A missing, mismatched, expired, or already-consumed state returns 401 `invalid_state`.

### redirect_uri and callback route

The GitHub OAuth App registers `https://<your-domain>/auth/callback` as its `redirect_uri`. Every provider returns to that one frontend route `/auth/callback`, which owns its navigation and sits outside the `(auth)` route group so no guard overrides the intended page. The provider the sign-in started with decides where the callback posts code and state: `/oauth/login` for GitHub, `/oauth/oidc/login` for the [OpenID Connect provider](oidc.md). Callback page behavior is owned by [frontend.md](frontend.md).

### Error handling matrix

| Failure                                  | Detected at                                  | HTTP / error code                             | User-visible behavior                                                                |
| ---------------------------------------- | -------------------------------------------- | --------------------------------------------- | ------------------------------------------------------------------------------------ |
| User denies authorization                | GitHub redirects with `?error=access_denied` | callback, frontend                            | "Authorization canceled" message → `/login`                                          |
| Frontend state mismatch                  | callback state differs from sessionStorage   | callback, frontend                            | "Login state error, please retry" message → `/login`                                 |
| Backend state mismatch or expiry         | ristretto lookup misses the state            | `/oauth/login` 401 `invalid_state`            | "Login timed out, please retry" message → `/login`                                   |
| State replayed                           | state already consumed (one-time use)        | `/oauth/login` 401 `invalid_state`            | same as above                                                                        |
| PKCE check fails                         | verifier mismatch at exchange                | `/oauth/login` 401 `oauth_exchange_failed`    | "Authorization verification failed" message → `/login`                               |
| GitHub exchange fails                    | token endpoint rejects                       | `/oauth/login` 401 `oauth_exchange_failed`    | same as above                                                                        |
| GitHub user info fetch fails             | GitHub API call fails                        | `/oauth/login` 502 `github_user_fetch_failed` | "Could not fetch GitHub account information" message → `/login`                      |
| Code missing or malformed                | callback query has no code                   | callback, frontend                            | "Invalid authorization callback" message → `/login`                                  |
| User closes the GitHub page or goes back | no callback occurs                           | frontend never learns                         | the user is back on the login page and clicks again; there is no stuck waiting state |
| Network drop                             | `POST /oauth/login` fetch fails              | callback, frontend catch                      | "Network error, please retry" message; stays on the callback page                    |

## Password login

### Hashing

Passwords are hashed with bcrypt at `bcrypt.DefaultCost` (10). The salt is generated internally with `crypto/rand`; verification compares in constant time and a mismatch returns `ErrMismatchedHashAndPassword`.

### Password policy

| Constraint     | Value         | Rationale                                                          |
| -------------- | ------------- | ------------------------------------------------------------------ |
| Minimum length | 8 characters  | length matters more than complexity                                |
| Maximum length | 72 characters | bcrypt byte limit                                                  |
| Complexity     | not enforced  | forced character classes push users into predictable substitutions |

The length check counts both runes and bytes: a password fails when its rune count is below 8, or when its rune count or byte length exceeds 72, so multi-byte characters cannot exceed bcrypt's 72-byte processing limit while the character count looks valid. Change-password prechecks the policy and returns 422 `password_too_short` or `password_too_long` rather than a generic validation error. The same policy gates the initial admin password at boot (the server fails to start when it is violated), admin user creation, and the `reset-password` CLI.

### Login lockout

Failed password logins are tracked per username in memory: 5 consecutive failures lock the account for 15 minutes (`maxLoginAttempts` and `lockDuration` in the auth service). While locked, every login — even with the correct password — returns 429 `account_locked` with the remaining minutes in the message and a `Retry-After` header in seconds; the failure count does not grow during a lock. A successful login or lock expiry resets the counter. The tracker is in-process, so it assumes a single instance and resets on restart. It is separate from the per-IP login rate limiter ([rate-limiting.md](rate-limiting.md)).

## Session management and post keys

### Sessions

Refresh-token rows are the user's sessions. `GET /api/v1/auth/sessions` lists the caller's refresh tokens newest first as `{ sessions }`; `DELETE /api/v1/auth/sessions/:token_id` revokes one owned session; `DELETE /api/v1/auth/sessions` revokes all refresh tokens while keeping the current access token alive until it expires. Admin endpoints under `/admin/users/:id/sessions` and `/admin/sessions/:token_id` list and revoke the same rows. A single-session revoke only matches active rows and returns 404 `not_found` when none matches.

### Post key rotation

`GET /api/v1/post-key` returns the caller's current post key and the account's creation time. `POST /api/v1/post-key/rotate` replaces it with a freshly generated unique key and returns `{ post_key }`; the old key stops resolving immediately. The PostKey middleware also rejects a disabled user's key with 403 `user_disabled`.

## Logout

| Token          | Logout action                                                                                                                |
| -------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| Access token   | SHA-256 hash stored in `token_blacklist` with TTL equal to the remaining lifetime; `AuthWithBlacklist` rejects it afterwards |
| Refresh tokens | every refresh token of the user is soft-revoked (`RevokeAllByUserID`)                                                        |

Revoking refresh tokens at logout prevents a residual refresh token from regaining access after the access token expires. Logout tolerates an expired access token (its claims still identify the user) and returns 200 with a message; it is a no-op when no access token is present.

## Auth error codes

| ErrCode                  | Value                      | HTTP | Scenario                                                                                                     |
| ------------------------ | -------------------------- | ---- | ------------------------------------------------------------------------------------------------------------ |
| `ErrInvalidCredentials`  | `invalid_credentials`      | 401  | wrong username or password                                                                                   |
| `ErrInvalidPassword`     | `invalid_password`         | 401  | current password is wrong on change-password                                                                 |
| `ErrUserDisabled`        | `user_disabled`            | 403  | account disabled (login, refresh completion, JWT middleware, PostKey middleware)                             |
| `ErrInvalidToken`        | `invalid_token`            | 401  | invalid, expired, blacklisted, or revoked token; `tv` mismatch; refresh replay                               |
| `ErrInvalidPostKey`      | `invalid_post_key`         | 403  | post key missing or does not resolve                                                                         |
| `ErrMissingState`        | `missing_state`            | 400  | `/oauth/login` request lacks the state parameter                                                             |
| `ErrMissingCode`         | `missing_code`             | 400  | `/oauth/login` request lacks the code parameter                                                              |
| `ErrInvalidState`        | `invalid_state`            | 401  | state mismatch, expiry, or replay                                                                            |
| `ErrOAuthExchangeFailed` | `oauth_exchange_failed`    | 401  | PKCE check or GitHub token exchange failed                                                                   |
| `ErrGitHubUserFetch`     | `github_user_fetch_failed` | 502  | GitHub user profile fetch failed (upstream fault)                                                            |
| `ErrAccountLocked`       | `account_locked`           | 429  | account locked after 5 consecutive failures; message carries remaining minutes, header carries `Retry-After` |
| `ErrPasswordTooShort`    | `password_too_short`       | 422  | new password below 8 characters                                                                              |
| `ErrPasswordTooLong`     | `password_too_long`        | 422  | new password over 72 characters or 72 bytes                                                                  |

The codes are defined in `backend/internal/service/auth/errors.go`; the OpenID Connect codes are tabulated in [oidc.md](oidc.md).

## References

- [api.md](api.md) — endpoint conventions and auth route classes
- [errors.md](errors.md) — error response format and code organization
- [rate-limiting.md](rate-limiting.md) — login and API rate limiters
- [oidc.md](oidc.md) — OpenID Connect sign-in: provider setup, token verification, account mapping
- [frontend.md](frontend.md) — token storage, automatic refresh, callback page
