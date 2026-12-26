# markpost 架构

[English](architecture.md) | 中文

改动源码树之前先读本文。它是代码库的有序地图 —— 组件、边界与新行为的落点；各子系统的契约见 [README.md](README.zh.md) 列出的参考页，决策理由见链接的 RFC。

## 本包是什么

markpost 是一个轻量发布服务：作者通过 HTTP API 发布 Markdown，或由 mailrise 把邮件消息转给它，得到一张由渲染缓存支撑的稳定、预渲染 HTML 页面。它以单个多架构 Docker 镜像交付（s6 监管 Caddy 与 Go），前置 Cloudflare CDN，由维护者自己的部署，以及驱动同一 API 的独立 CLI 和 MCP 服务端共同使用。

## 组件

| 组件        | 职责                                                                    | 对外接口                      |
| ----------- | ----------------------------------------------------------------------- | ----------------------------- |
| `backend/`  | Go 服务：Gin 处理器、GORM 持久化、JWT 认证、异步投递扇出、OpenTelemetry | `/api/v1/*` REST              |
| `frontend/` | 管理与用户控制台：Next.js 16 静态导出、React 19                         | Caddy 提供的静态包            |
| `cli/`      | 面向脚本与 agent 的独立 `markpost` 客户端                               | `markpost <subcommand>`       |
| `mcp/`      | 把 API 暴露给模型的 markpost-mcp MCP 服务端                             | MCP 工具                      |
| `e2e/`      | 针对生产形态 compose 的 Playwright chromium 套件                        | `pnpm test`                   |
| `devops/`   | dev.py compose 环境、Dockerfile、ansible 部署                           | `python3 devops/dev.py <cmd>` |
| `docker/`   | 生产 s6 镜像构建                                                        | `docker/build.py`             |
| `docs/`     | 文档索引、参考页、运维指南                                              | —                             |
| `.agents/`  | 驱动开发循环的 skill 与 RFC                                             | —                             |

## 后端形态

- 三层加一个组装根：`domain` 按功能包组织（user、post、delivery、audit、settings），容纳模型、仓储接口与跨领域哨兵错误；`service` 承载应用逻辑（auth、post、delivery、admin、me）与包内局部接口；`infra` 用 GORM 实现领域仓储并内嵌 SQL 迁移；`api/rest/v1` 放 Gin 处理器与 DTO，旁边是 `middleware`、`apierr`、`config`、`jobs`、`observability`、`web` 与 `testutil`。
- 依赖只向内指：`domain` 只导入同层领域包，`service` 导入 domain、config 与 `pkg`，`infra` 导入 domain 与 config，`api` 导入 service 接口加领域类型，`pkg` 只依赖标准库与外部模块。service 包之间禁止横向导入，协作经由领域端口完成。
- 四处被接受的偏离：`apierr` 因导入 `service` 而留在 `internal/`；`api` 仅为 DTO 类型导入 service 包，处理器通过局部接口调用；`DeliveryJob` 与 `DeliveryEnqueuer` 作为 post 聚合的投递端口放在 `domain/post`；`service/admin` 声明自己的列表接口，因为其跨聚合查询不属于任何领域仓储。
- 请求链：`gin.New()`（不是 `gin.Default()`），随后是 otelgin、`ActiveRequests`、i18n 本地化器、`Fallback` panic 恢复与 CORS；`/api/v1` 组追加 `NoStore`，认证组追加 `AuthWithBlacklist`，管理组追加 `RequireAdmin`，限流器按路由类别挂载，根路由为 `POST /:post_key`、`GET /:id` 与 `GET /static/:filename`。入口是 `cmd/server` 以及 `cmd/` 下的子命令文件。

## 前端形态

控制台是纯静态导出（`output: "export"`）：不交付 Node 运行时，Caddy 提供导出的静态包，并把 `/api/v1`、`/static`、`/swagger`、`/mpk-*`、`/p-*` 反向代理到 Go。路由守卫只在浏览器里承担导航体验；授权由后端 API 强制。细节见 [frontend.md](frontend.zh.md)。

## 新行为的落点

- 新增 HTTP 路由：在 `backend/internal/api/rest/v1` 加处理器，业务规则放 `backend/internal/service/<domain>`，持久化放 `backend/internal/infra` 并在 `backend/internal/infra/migrations/` 加迁移，最后在 `cmd/server/main.go` 装配。
- 新增领域错误：在所属领域的错误文件加错误码，并在后端语言文件加消息，遵循 [errors.md](errors.zh.md) 与 [localization.md](localization.zh.md)。
- 控制台工作留在 `frontend/` 内，遵守 [frontend.md](frontend.zh.md) 描述的静态导出约束。
- 跨切面契约写进所属参考页，并由 `.agents/rfcs/` 下的 RFC 决策；运维流程写在 [README.md](README.zh.md) 索引的运维指南里。

贡献者入口见 [development.md](development.zh.md) 与 [testing.md](testing.zh.md)；文档规则见 [AGENTS.md](AGENTS.md)。
