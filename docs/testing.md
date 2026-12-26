# Testing

English | [中文](testing.zh.md)

Where each kind of behavior is verified and how to run it. Backend tests run against a real PostgreSQL container, frontend tests against MSW, and e2e tests against the production-shaped stack; the contributor setup is in [development.md](development.md).

## Tiers

| Tier     | Runs                                                               | Owns                                                |
| -------- | ------------------------------------------------------------------ | --------------------------------------------------- |
| Backend  | `go test ./...` in `backend/` with a testcontainers PostgreSQL     | handlers, services, repositories, SQL, migrations   |
| Frontend | `pnpm test:run` in `frontend/` (Vitest jsdom + MSW)                | components, hooks, client state                     |
| E2E      | `pnpm test` in `e2e/` (Playwright chromium) or the dagger module   | user flows against the built stack                  |
| CLI      | `go test ./...` in `cli/` (httptest fake) and the acceptance suite | command behavior against a real server              |
| MCP      | `go test ./...` and `go test --tags e2e ./e2e` in `mcp/`           | tool schemas and DTO drift against the real backend |

## Backend tests

- Test files sit beside their source (`post.go` → `post_test.go`).
- `infra.SetupTestDB(t)` starts or reuses a PostgreSQL testcontainer, applies the embedded migrations, and truncates data between tests; packages calling it route `TestMain` through `infra.RunTestMain` so the container outlives individual tests and the package terminates it.
- Service and handler tests use the real repositories against that database — there is no mock repository layer. Handler tests drive a Gin router through `httptest`.
- A Docker daemon is required; `TESTCONTAINERS_SKIP=1` skips the container-backed tests.

```bash
cd backend
go test ./...                        # all tests
go test ./internal/service/post/...  # one package
```

## Frontend tests

- Vitest with Testing Library, MSW, and jest-dom; `vitest.config.ts` sets jsdom, `src/test/setup.ts`, and V8 coverage.
- Test files are co-located with source as `*.test.ts(x)` or `*.spec.ts(x)`.
- `src/test/setup.ts` starts MSW with `onUnhandledRequest: 'error'` and resets handlers after each test; `src/mocks/handlers.ts` holds the API handlers; `src/test/utils.tsx` renders with the query client, next-intl, the locale provider, and a `next/navigation` mock.

```bash
cd frontend
pnpm test          # watch mode
pnpm test:run      # single run (CI)
```

## E2E tests

- A separate workspace under `e2e/` using Playwright with chromium only, run against the production-shaped compose stack.
- The dagger module runs each spec in an isolated sandbox of PostgreSQL, backend, frontend, and Playwright containers — the CI-fidelity path.

```bash
cd e2e && pnpm test
dagger call -m e2e all --source ..
dagger call -m e2e test --test-file=login.spec.ts --source ..
```

## CLI and MCP tests

- The CLI unit tests run against `internal/testserver`, an httptest fake backend, and assert exact output through the in-process app; `go test -tags acceptance ./acceptance` runs the built binary against a real server, requires `MARKPOST_E2E_BASE_URL`, `MARKPOST_E2E_USERNAME`, and `MARKPOST_E2E_PASSWORD`, and skips without them.
- The MCP module has unit tests plus a tag-gated e2e suite that builds the real backend; the tool surface is pinned by the snapshot at `mcp/internal/tools/testdata/tools.json`, regenerated with `go test ./internal/tools -run TestToolSnapshot -update` after an intentional tool change.
