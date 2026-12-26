# 测试

[English](testing.md) | 中文

各类行为在哪里验证、如何运行。后端测试跑在真实 PostgreSQL 容器上，前端测试跑在 MSW 上，e2e 测试跑在生产形态的整套服务上；贡献者环境见 [development.md](development.zh.md)。

## 层级

| 层级 | 运行方式                                                      | 拥有范围                          |
| ---- | ------------------------------------------------------------- | --------------------------------- |
| 后端 | `backend/` 下的 `go test ./...`，配 testcontainers PostgreSQL | 处理器、服务、仓储、SQL、迁移     |
| 前端 | `frontend/` 下的 `pnpm test:run`（Vitest jsdom + MSW）        | 组件、钩子、客户端状态            |
| E2E  | `e2e/` 下的 `pnpm test`（Playwright chromium）或 dagger 模块  | 针对构建后整套服务的用户流程      |
| CLI  | `cli/` 下的 `go test ./...`（httptest 假后端）与验收套件      | 针对真实服务端的命令行为          |
| MCP  | `mcp/` 下的 `go test ./...` 与 `go test --tags e2e ./e2e`     | 工具模式与针对真实后端的 DTO 漂移 |

## 后端测试

- 测试文件与源码同目录（`post.go` → `post_test.go`）。
- `infra.SetupTestDB(t)` 启动或复用 PostgreSQL testcontainer，应用内嵌迁移，并在测试之间清空数据；调用它的包把 `TestMain` 交给 `infra.RunTestMain`，让容器跨单个测试存活并由该包自行终止。
- 服务与处理器测试针对该数据库使用真实仓储 —— 没有 mock 仓储层。处理器测试通过 `httptest` 驱动 Gin 路由。
- 需要 Docker daemon；`TESTCONTAINERS_SKIP=1` 跳过依赖容器的测试。

```bash
cd backend
go test ./...                        # all tests
go test ./internal/service/post/...  # one package
```

## 前端测试

- Vitest 配 Testing Library、MSW 与 jest-dom；`vitest.config.ts` 设置 jsdom、`src/test/setup.ts` 与 V8 覆盖率。
- 测试文件与源码同目录，命名为 `*.test.ts(x)` 或 `*.spec.ts(x)`。
- `src/test/setup.ts` 以 `onUnhandledRequest: 'error'` 启动 MSW 并在每个测试后重置处理器；`src/mocks/handlers.ts` 存放 API 处理器；`src/test/utils.tsx` 以 query client、next-intl、locale provider 与 `next/navigation` mock 渲染组件。

```bash
cd frontend
pnpm test          # watch mode
pnpm test:run      # single run (CI)
```

## E2E 测试

- `e2e/` 下的独立工作区，只用 Playwright chromium，针对生产形态的 compose 栈运行。
- dagger 模块把每个 spec 放进由 PostgreSQL、后端、前端与 Playwright 容器组成的隔离沙箱运行 —— 与 CI 一致的路径。

```bash
cd e2e && pnpm test
dagger call -m e2e all --source ..
dagger call -m e2e test --test-file=login.spec.ts --source ..
```

## CLI 与 MCP 测试

- CLI 单元测试针对 httptest 假后端 `internal/testserver` 运行，并通过进程内应用断言精确输出；`go test -tags acceptance ./acceptance` 用构建出的二进制针对真实服务端运行，需要 `MARKPOST_E2E_BASE_URL`、`MARKPOST_E2E_USERNAME` 与 `MARKPOST_E2E_PASSWORD`，缺失时跳过。
- MCP 模块有单元测试，以及一个会构建真实后端的 tag 门控 e2e 套件；工具面由 `mcp/internal/tools/testdata/tools.json` 的快照固定，有意变更工具后用 `go test ./internal/tools -run TestToolSnapshot -update` 重新生成。
