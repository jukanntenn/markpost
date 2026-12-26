# Development guide

English | [中文](development.zh.md)

How to set up and run markpost locally. The documentation rules live in [AGENTS.md](AGENTS.md); deployment is covered by [deployment.md](deployment.md); the test tiers are in [testing.md](testing.md); the agent-driven development loop runbook is [agent-loop-runbook.md](agent-loop-runbook.md).

## Prerequisites

| Tool                    | Version     | Install                                                                 |
| ----------------------- | ----------- | ----------------------------------------------------------------------- |
| Go                      | 1.26+       | [go.dev/dl](https://go.dev/dl/)                                         |
| Node.js                 | 24+         | [nodejs.org](https://nodejs.org/)                                       |
| pnpm                    | 11+         | [pnpm.io/installation](https://pnpm.io/installation)                    |
| Docker & Docker Compose | Compose v2+ | [docs.docker.com/get-docker](https://docs.docker.com/get-docker/)       |
| Python 3                | 3.12+       | [python.org](https://www.python.org/downloads/)                         |
| golangci-lint           | latest      | [golangci-lint.run/install](https://golangci-lint.run/welcome/install/) |
| air                     | latest      | [github.com/cosmtrek/air](https://github.com/cosmtrek/air#installation) |

Swagger generation uses `swag` pinned in `backend/go.mod` via `go tool` — no standalone install. PostgreSQL runs as a container; no local database install is needed.

## Quick start

### Option 1 — `dev.py` (recommended)

Starts PostgreSQL, the backend, and the frontend in Docker Compose:

```bash
python3 devops/dev.py start   # start all services
python3 devops/dev.py stop    # stop all services
python3 devops/dev.py logs [backend|frontend|postgres]
```

- Frontend: <http://localhost:3034>
- Backend: <http://localhost:7330>
- Database: `docker exec markpost-postgres psql -U markpost` — the dev compose publishes no Postgres port.

### Option 2 — VS Code / Cursor / Trae tasks

`.vscode/tasks.json` provides **Start All**, **Start Backend** (runs `air` with dev JWT keys), and **Start Frontend** (`pnpm dev`). Run them from **Tasks: Run Task**; `air` and `pnpm` must be on `PATH`.

### Option 3 — Manual

Running on the host requires a PostgreSQL 17 reachable at the configured DSN.

```bash
cd backend && cp config.example.toml config.toml && air   # edit [db] dsn first
cd frontend && pnpm dev
```

The backend listens on <http://localhost:7330> (`debug = true` enables debug mode and `/swagger`); the frontend on <http://localhost:3034>.

## Lint and format

prek owns every format and lint invocation (root `prek.toml`, `backend/prek.toml`, `frontend/prek.toml`). After `prek install`, `git commit` runs the hooks; on demand:

```bash
prek run --all-files                  # everything CI's lint job runs
prek run --group fmt --files <path>   # fixers for specific files
```

Per-tree commands remain `golangci-lint run` in `backend/` and `pnpm lint` in `frontend/`.

## Tests

Backend tests need a running Docker daemon (they start a real PostgreSQL container via testcontainers-go); set `TESTCONTAINERS_SKIP=1` to skip them. Frontend tests run with Vitest; the e2e workspace uses Playwright chromium. Commands and conventions are in [testing.md](testing.md).

## Build and generate

```bash
cd backend && go build ./cmd/server
cd frontend && pnpm build
cd backend && go generate ./...
```

`go generate ./...` regenerates the Swagger docs, the embedded fingerprinted CSS/JS assets, and [metrics.md](metrics.md). Swagger UI is served at `/swagger/index.html` when the backend runs with `debug = true`.

## Configuration

The backend reads three sources (highest priority first): environment variables with the `MARKPOST_` prefix and `__` nesting, `config.toml` next to the binary or given with `-c`, and built-in defaults. `backend/config.example.toml` is the full key reference; [configuration.md](configuration.md) owns the loading rules. The frontend reads one variable, `BACKEND_URL`, which feeds the dev-server rewrites in `next.config.ts` for `/api/v1` and `/swagger`; production Caddy owns those paths, so it affects local development only.
