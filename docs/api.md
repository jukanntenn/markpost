# API design

English | [中文](api.zh.md)

markpost exposes a REST API under `/api/v1`, styled after the [GitHub REST API](https://docs.github.com/rest). Routes and per-endpoint request/response fields are not restated here: the generated Swagger document at [`backend/docs/swagger.json`](../backend/docs/swagger.json) is the authoritative catalog, and the interactive UI is served at `/swagger` when `debug = true`. This page owns the conventions Swagger does not express: URL shape, method and status semantics, list envelopes, authentication classes, and the boundaries to the error and rate-limit contracts.

## URL design

| Pattern              | Rule                | Examples                                                                                                                |
| -------------------- | ------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| Collection           | plural nouns        | `/posts`, `/delivery/channels`, `/admin/users`                                                                          |
| Singleton / service  | singular noun       | `/post-key`, `/health`, `/oauth`, `/auth`                                                                               |
| Nesting              | expresses ownership | `/delivery/channels/:id`, `/admin/delivery/channels`                                                                    |
| Admin namespace      | `/admin` prefix     | the delivery domain's admin endpoints nest under `/admin/delivery/*`                                                    |
| Functional endpoints | verb namespaces     | `/auth/*` (login, refresh, logout, change-password, sessions), `/oauth/*` (providers, url, login, oidc/url, oidc/login) |

Every path segment is kebab-case (`/post-key`, `/change-password`). The REST API is versioned by path under `/api/v1`; a breaking revision would use `/api/v2`.

### Root-level routes

| Method | Path         | Purpose                                                                                                                                                      |
| ------ | ------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| POST   | `/:post_key` | external delivery creates a post; the post key in the URL path authenticates through the PostKey middleware                                                  |
| GET    | `/:id`       | renders a post as HTML, or returns its source with `?format=raw` — Markdown for a Markdown post, the stored message as a `.eml` attachment for an email post |

These routes sit outside `/api/v1` and are not part of the JSON REST collection.

## HTTP method semantics

| Method | Semantics                                                | Success status                                                                                             |
| ------ | -------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------- |
| GET    | read                                                     | 200                                                                                                        |
| POST   | create or action                                         | 201 when it creates a resource; 200 for action endpoints (login, refresh, logout, change-password, rotate) |
| PATCH  | partial update; omitted fields keep their current values | 200                                                                                                        |
| PUT    | upsert of a named singleton (admin runtime settings)     | 200                                                                                                        |
| DELETE | delete or revoke                                         | 204 No Content (empty body) by default                                                                     |

PATCH, not PUT, is the update verb for resources. DELETE returns 204 for post and delivery-channel deletes (`DELETE /posts/:id`, `DELETE /admin/posts/:id`, `DELETE /delivery/channels/:id`), but endpoints whose response is a JSON result return 200 instead: session revocation (`DELETE /auth/sessions`, `DELETE /auth/sessions/:token_id`, `DELETE /admin/users/:id/sessions`, `DELETE /admin/sessions/:token_id`) returns `{ "revoked": true }`, and the admin deletes that report affected rows (`DELETE /admin/users/:id`, `DELETE /admin/delivery/channels/:id`) return `{ "deleted": <count> }`.

## Error responses

| Scenario                                                                                                | Status | ErrCode               |
| ------------------------------------------------------------------------------------------------------- | ------ | --------------------- |
| Malformed request (JSON deserialization failure, empty body, type mismatch)                             | 400    | `ErrInvalidRequest`   |
| Field validation failure (required, length, format, custom rule)                                        | 422    | `ErrValidation`       |
| Business rule violation detected in a service (password policy, title or body size, keyword expression) | 422    | the domain's own code |

The 400-vs-422 split is semantic: 400 means the request could not be parsed; 422 means it parsed but a field or business rule rejected it. The response body shape, the error-code organization, and the validation pipeline are owned by [errors.md](errors.md). `code` is machine-readable; `message` is human-readable and localized.

## List responses

Paginated list endpoints return a flat wrapper `{ items, total, page, limit, total_pages }` (the admin audit-log list adds a `facets` field). `page` defaults to 1, `limit` defaults to 20 and is capped at 100 (a larger `limit` is a 400), and offset is `(page - 1) * limit`. The item array is always named `items` so client types stay uniform across resources. Non-paginated collections return `{ items }` only — `GET /delivery/channels` has no `total` — and the session listings return `{ sessions }`.

## Authentication model

| Route class                                                                              | Authentication                | Middleware        | Rate limiting                                                                                                       |
| ---------------------------------------------------------------------------------------- | ----------------------------- | ----------------- | ------------------------------------------------------------------------------------------------------------------- |
| Public read (`GET /:id`)                                                                 | none                          | —                 | L1 per-IP                                                                                                           |
| Public write (`POST /:post_key`)                                                         | PostKey (key in the URL path) | PostKey           | L2 per-user_id (10/min + 1000/day)                                                                                  |
| Authenticated API (`/api/v1/*` protected)                                                | JWT Bearer                    | AuthWithBlacklist | writes L3 per-user_id (30/min); reads unlimited                                                                     |
| Public API (`/oauth/*`, `/auth/login`, `/auth/refresh`, `/health`, `/ready`, `/version`) | none                          | —                 | login endpoints use the dedicated login limiter (5/min per IP); `/auth/refresh` and the health probes are unlimited |

Both authentication modes set `user_id` in the gin context, so rate limiting is uniform along the user_id dimension. The PostKey middleware rejects a disabled user's key with 403 `user_disabled`. The JWT middleware re-reads the user row on every request and rejects a missing or inactive user, a blacklisted token, and a token whose `tv` claim differs from the user's `token_version`. Authentication flows are in [auth.md](auth.md).

## Rate limiting

Rate-limit tiers, dimensions, response headers, CORS exposure, and the `Retry-After` header on 429 are owned by [rate-limiting.md](rate-limiting.md).
