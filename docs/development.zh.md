# 开发指南

[English](development.md) | 中文

如何在本地搭建并运行 markpost。文档规则见 [AGENTS.md](AGENTS.md)；部署见 [deployment.md](deployment.zh.md)；测试层级见 [testing.md](testing.zh.md)；代理驱动开发循环手册见 [agent-loop-runbook.md](agent-loop-runbook.zh.md)。

## 前置条件

| 工具                    | 版本        | 安装                                                                    |
| ----------------------- | ----------- | ----------------------------------------------------------------------- |
| Go                      | 1.26+       | [go.dev/dl](https://go.dev/dl/)                                         |
| Node.js                 | 24+         | [nodejs.org](https://nodejs.org/)                                       |
| pnpm                    | 11+         | [pnpm.io/installation](https://pnpm.io/installation)                    |
| Docker & Docker Compose | Compose v2+ | [docs.docker.com/get-docker](https://docs.docker.com/get-docker/)       |
| Python 3                | 3.12+       | [python.org](https://www.python.org/downloads/)                         |
| golangci-lint           | latest      | [golangci-lint.run/install](https://golangci-lint.run/welcome/install/) |
| air                     | latest      | [github.com/cosmtrek/air](https://github.com/cosmtrek/air#installation) |

Swagger 生成使用 `backend/go.mod` 里通过 `go tool` 固定的 `swag`，无需单独安装。PostgreSQL 以容器运行，无需本地安装数据库。

## 快速开始

### 方式 1 —— `dev.py`（推荐）

在 Docker Compose 中启动 PostgreSQL、后端与前端：

```bash
python3 devops/dev.py start   # start all services
python3 devops/dev.py stop    # stop all services
python3 devops/dev.py logs [backend|frontend|postgres]
```

- 前端：<http://localhost:3034>
- 后端：<http://localhost:7330>
- 数据库：`docker exec markpost-postgres psql -U markpost` —— dev compose 不发布 Postgres 端口。

### 方式 2 —— VS Code / Cursor / Trae 任务

`.vscode/tasks.json` 提供 **Start All**、**Start Backend**（带开发 JWT 密钥运行 `air`）与 **Start Frontend**（`pnpm dev`）。在 **Tasks: Run Task** 中运行；`air` 与 `pnpm` 必须在 `PATH` 上。

### 方式 3 —— 手动

在宿主机运行需要一台可通过配置的 DSN 访问的 PostgreSQL 17。

```bash
cd backend && cp config.example.toml config.toml && air   # edit [db] dsn first
cd frontend && pnpm dev
```

后端监听 <http://localhost:7330>（`debug = true` 开启调试模式与 `/swagger`）；前端监听 <http://localhost:3034>。

## 格式化与 lint

所有格式化与 lint 调用归 prek 管理（根 `prek.toml`、`backend/prek.toml`、`frontend/prek.toml`）。`prek install` 之后，`git commit` 会运行钩子；按需运行：

```bash
prek run --all-files                  # everything CI's lint job runs
prek run --group fmt --files <path>   # fixers for specific files
```

各子树命令保留为 `backend/` 下的 `golangci-lint run` 与 `frontend/` 下的 `pnpm lint`。

## 测试

后端测试需要运行中的 Docker daemon（通过 testcontainers-go 启动真实 PostgreSQL 容器）；设置 `TESTCONTAINERS_SKIP=1` 可跳过。前端测试用 Vitest；e2e 工作区使用 Playwright chromium。命令与约定见 [testing.md](testing.zh.md)。

## 构建与生成

```bash
cd backend && go build ./cmd/server
cd frontend && pnpm build
cd backend && go generate ./...
```

`go generate ./...` 重新生成 Swagger 文档、内嵌的带指纹 CSS/JS 资源与 [metrics.md](metrics.zh.md)。后端以 `debug = true` 运行时，Swagger UI 位于 `/swagger/index.html`。

## 配置

后端读取三类来源（优先级由高到低）：带 `MARKPOST_` 前缀、用 `__` 嵌套的环境变量；与二进制同目录或经 `-c` 指定的 `config.toml`；内置默认值。`backend/config.example.toml` 是完整的键参考；加载规则归 [configuration.md](configuration.zh.md)。前端只读一个变量 `BACKEND_URL`，它供 `next.config.ts` 中针对 `/api/v1` 与 `/swagger` 的开发服务器重写使用；生产环境这些路径归 Caddy，因此它只影响本地开发。
