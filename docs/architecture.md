# markpost architecture

English | [中文](architecture.zh.md)

Read this before changing the source tree. It is the ordered map of the codebase — components, boundaries, and where new behavior goes; each subsystem's contract lives in the reference page listed in [README.md](README.md), and decision rationale lives in the linked RFCs.

## What this package is

markpost is a lightweight publishing service: an author posts Markdown over the HTTP API, or mailrise relays an email message to it, and gets a stable, pre-rendered HTML page backed by a render cache. It ships as one multi-arch Docker image (s6 supervises Caddy + Go), fronted by a Cloudflare CDN, and is consumed by the maintainer's own deployment plus a standalone CLI and an MCP server that drive the same API.

## Components

| Component   | Responsibility                                                                                  | Public surface                |
| ----------- | ----------------------------------------------------------------------------------------------- | ----------------------------- |
| `backend/`  | The Go service: Gin handlers, GORM persistence, JWT auth, async delivery fan-out, OpenTelemetry | `/api/v1/*` REST              |
| `frontend/` | The admin/user console: Next.js 16 static export, React 19                                      | static bundle served by Caddy |
| `cli/`      | Standalone `markpost` client for scripting and agents                                           | `markpost <subcommand>`       |
| `mcp/`      | markpost-mcp MCP server exposing the API to models                                              | MCP tools                     |
| `e2e/`      | Playwright chromium suite against the production-shaped compose                                 | `pnpm test`                   |
| `devops/`   | dev.py compose environment, Dockerfiles, ansible deploy                                         | `python3 devops/dev.py <cmd>` |
| `docker/`   | Production s6 image build                                                                       | `docker/build.py`             |
| `docs/`     | Documentation index, reference pages, operation guides                                          | —                             |
| `.agents/`  | Skills and RFCs driving the development loop                                                    | —                             |

## Backend shape

- Three layers plus a composition root: `domain` holds feature packages (user, post, delivery, audit, settings) with their models, repository interfaces, and the cross-domain sentinel errors; `service` holds application logic (auth, post, delivery, admin, me) and package-local interfaces; `infra` implements the domain repositories with GORM and embeds the SQL migrations; `api/rest/v1` holds Gin handlers and DTOs, with `middleware`, `apierr`, `config`, `jobs`, `observability`, `web`, and `testutil` beside them.
- Dependencies point inward: `domain` imports only same-layer domain packages, `service` imports domain, config, and `pkg`, `infra` imports domain and config, `api` imports service interfaces plus domain types, and `pkg` depends on the standard library and external modules only. Lateral imports between service packages are forbidden; collaboration goes through a domain port.
- Four accepted deviations: `apierr` lives in `internal/` because it imports `service`; `api` imports service packages for DTO types only, calling handlers through local interfaces; `DeliveryJob` and `DeliveryEnqueuer` live in `domain/post` as the post aggregate's delivery port; `service/admin` declares its own lister interfaces because its cross-aggregate queries exist on no domain repository.
- Request chain: `gin.New()` (not `gin.Default()`) followed by otelgin, `ActiveRequests`, the i18n localizer, `Fallback` panic recovery, and CORS; the `/api/v1` group adds `NoStore`, the authenticated group adds `AuthWithBlacklist`, the admin group adds `RequireAdmin`, rate limiters attach per route class, and the root routes are `POST /:post_key`, `GET /:id`, and `GET /static/:filename`. Entry points are `cmd/server` plus the subcommand files in `cmd/`.

## Frontend shape

The console is a pure static export (`output: "export"`): no Node runtime ships, Caddy serves the exported bundle and reverse-proxies `/api/v1`, `/static`, `/swagger`, `/mpk-*`, and `/p-*` to Go. Route guards run in the browser for navigation UX only; authorization is enforced by the backend API. Details are in [frontend.md](frontend.md).

## Where new behavior goes

- An HTTP route adds a handler under `backend/internal/api/rest/v1`, business rules under `backend/internal/service/<domain>`, and persistence under `backend/internal/infra` plus a migration in `backend/internal/infra/migrations/`, wired in `cmd/server/main.go`.
- A domain error gets a code in the owning domain's error file and a message in the backend locale files, following [errors.md](errors.md) and [localization.md](localization.md).
- Console work stays under `frontend/` within the static-export constraint described in [frontend.md](frontend.md).
- Cross-cutting contracts are specified in their reference page and decided in an RFC under `.agents/rfcs/`; operational procedures live in the operation guides indexed by [README.md](README.md).

The contributor entry points are [development.md](development.md) and [testing.md](testing.md); the documentation rules are in [AGENTS.md](AGENTS.md).
