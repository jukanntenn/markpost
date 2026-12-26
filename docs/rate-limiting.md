# Rate limiting

English | [中文](rate-limiting.zh.md)

Request throttling for the public read path, authenticated write paths, and login endpoints: four independent token-bucket limiters on tollbooth v8, each scoped to a route class and keyed on the dimension that identifies the actor. Wiring lives in `cmd/server/main.go` (`SetupRoutes`) and `internal/middleware/rate_limit.go`; configuration lives in `[ratelimit]`. Rationale: [the read-path performance pass RFC](../.agents/rfcs/implemented/architecture/2026-07-09-read-path-performance-pass.md).

## The four limiters

| Limiter               | Routes                                                                                                                                                                               | Key       | Rate (default)                                                                        |
| --------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | --------- | ------------------------------------------------------------------------------------- |
| **read** (L1)         | `GET /:id` (public post render)                                                                                                                                                      | client IP | 100/s, burst 200                                                                      |
| **public_write** (L2) | `POST /:post_key`                                                                                                                                                                    | `user_id` | 10/min (0.1667/s), burst 20; **plus** a daily cap of 1000/day (0.01157/s, burst 1000) |
| **authed_write** (L3) | JWT group write routes (`POST /auth/logout`, `POST /auth/change-password`, `POST /post-key/rotate`, delivery channel writes, `DELETE /posts/:id`, session revocations, admin writes) | `user_id` | 30/min (0.5/s), burst 60                                                              |
| **login**             | `POST /auth/login`, `POST /oauth/login`                                                                                                                                              | client IP | 5/min (0.0833/s), burst 5                                                             |

- **L1** is generous because the CDN absorbs most reads; it governs only the fraction that revalidates against the origin, and IP is the only identifier available on the public read path.
- **L2** keys on `user_id`, set by the `PostKey` middleware before the limiter runs; rotating a post key cannot evade the limit, and the dimension matches L3. The 10/min and 1000/day caps are the business hard limits.
- **L3** keys on `user_id` from the JWT (`AuthWithBlacklist`). Reads (GET) stay outside the limiter so listing does not consume the write budget.
- **login** is a dedicated per-IP limiter for credential endpoints, which have no authenticated identity to key on; the tight 5/min default blunts credential stuffing.

Tollbooth's token bucket has a fixed 1-second window, so L2's daily cap is a second limiter at `1000/86400` per second with burst 1000 — "1000 per day, spendable in a burst." A user who spends all 1000 tokens at UTC midnight waits ~86 seconds per extra token, acceptable for low-frequency authoring and avoiding a date-keyed counter.

**429 responses** carry `Retry-After` computed from the bucket's refill time and a custom i18n JSON body via `apierr.RespondError`; tollbooth's own response writer is bypassed. The middleware sets no `RateLimit-*` headers; the default CORS expose list includes `Retry-After`, the `X-Rate-Limit-*` set, and `RateLimit-Limit`, `RateLimit-Reset`, and `RateLimit-Remaining` so browser clients can read them when present (`config.go`).

**Anonymous clients.** An empty `c.ClientIP()` yields `429` immediately rather than collapsing anonymous clients into a shared `"unknown"` bucket, so one anonymous attacker cannot exhaust everyone's limit. An unresolvable `user_id` on a user-keyed limiter likewise yields `429`, so the limiter must run after the auth middleware that sets it. `429` over `400` because the semantic is "you are being rate-limited," not "malformed request."

**Exemptions.** `GET /api/v1/health`, `GET /api/v1/ready`, and `GET /api/v1/version` are registered outside every limiter group; healthchecks hit health on a loopback timer and uptime monitors poll ready, and subjecting them to L1 would cause false-positive health failures under load.

## Client IP recovery

The middleware calls gin's `c.ClientIP()` (which applies trusted-proxy logic) and passes the result to `tollbooth.LimitByKeys`; tollbooth's own `SetIPLookup` performs no trusted-proxy validation. In the SaaS topology all traffic flows Client → Cloudflare → host Caddy gateway → container Caddy → Go: Cloudflare asserts `CF-Connecting-IP`, the `backend_xff` Caddy snippet rewrites `X-Forwarded-For` to that single value, gin trusts loopback (`127.0.0.1`, `::1`), and the origin firewall plus loopback-only port publish anchor the header's authenticity. `gin.PlatformCloudflare` is not used because it performs no CIDR check. Firewall CIDR maintenance and the full relay are in [cloudflare.md](cloudflare.md).

## Configuration

Defaults live in `backend/config.example.toml` under `[ratelimit.read]`, `[ratelimit.public_write]`, `[ratelimit.authed_write]`, and `[ratelimit.login]`, matching the table above; every value is operator-tunable and env-mapped under `MARKPOST_RATELIMIT__*`. `internal/middleware/rate_limit_fuzz_test.go` fuzzes key construction, and `rate_limit_test.go` covers limiter isolation, the anonymous-429 path, and the health exemption.
