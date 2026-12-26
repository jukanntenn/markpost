# markpost-mcp 服务器

[English](mcp-server.md) | 中文

`markpost-mcp` 通过 Model Context Protocol 把运行中的 markpost 实例暴露给 AI（人工智能）agent（智能体）。它是位于 `mcp/` 的独立 Go 模块（`github.com/jukanntenn/markpost/mcp`），只通过实例的公开契约（`/api/v1` REST API 与两个公开帖子端点）与其交互，不导入后端的任何内容，因此可以独立构建、独立发布，一个二进制即可指向任意实例。架构参照 [github/github-mcp-server](https://github.com/github/github-mcp-server)：一层薄的强类型 REST 客户端，外包一层把后端 JSON 原样返回的 MCP 工具处理器。MCP 层使用官方 [`modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk) v1.7.0；工具以强类型处理器声明，其 JSON Schema 由 SDK 从参数结构体推导。安装与配置见 [mcp.zh.md](mcp.zh.md)，决策理由见[决策记录](../.agents/rfcs/implemented/feature/2026-09-03-mcp-server.zh.md)。

## 工具集

- 四个工具集对应 REST 面：`posts`、`delivery`、`account` 默认开启；`admin` 需显式开启，因为多数凭据并非 admin，而它的工具破坏性最强。共 47 个工具；完整目录（名称、描述、注解、schema）即 `mcp/internal/tools/testdata/tools.json` 快照。
- 命名采用 `verb_noun`；admin 工具带 `admin_` 前缀，对应 REST 的 `/admin`。
- `--toolsets`（或 `MARKPOST_MCP_TOOLSETS`）选择启用的工具集；`all` 展开为全部工具集。注册前会先校验所有请求的名称，因此拼写错误会在启动时报错，不会留下半装配的服务器。
- `--read-only`（或 `MARKPOST_MCP_READ_ONLY`）在注册时移除全部写工具，这是服务端保证，不是客户端承诺。只读工具带 `ReadOnlyHint: true`，破坏性工具带 `DestructiveHint: true`。
- `create_post` 通过已认证的 `GET /api/v1/post-key` 取得调用方的 post key，向公开的 `POST /{post_key}` 端点提交 `{title, body}`，并返回 `{id, url}`，其中 URL 由实例基址拼成。`get_post` 请求 `GET /{qid}?format=raw`，返回 Markdown 源码而非渲染后的 HTML。
- 工具输出是后端 REST JSON 的原样缩进文本；工具错误携带后端自己的错误码、消息与 HTTP 状态，因此 agent 看到的是 markpost 的语义，而非客户端的转述。

## 认证

- markpost 没有个人访问令牌，且访问令牌默认 24 小时后过期，因此服务器用环境变量中的用户名与密码认证：`MARKPOST_MCP_USERNAME` 和 `MARKPOST_MCP_PASSWORD`，刻意只走环境变量、绝不作为 flag，以免凭据进入 shell 历史。
- 启动时即主动登录，因此错误的 URL 或凭据会立即失败，而不是等到第一次工具调用；markpost 的 refresh token 轮换返回的每个新令牌对都会被保存。
- 任一已认证调用收到 401 时，会在客户端互斥锁下执行一次恢复：用当前 refresh token 刷新，若被拒绝则重新登录；比较失败的访问令牌可避免并发刷新，否则重放同一个 refresh token 会触发后端的令牌盗用复用检测。
- `change_my_password` 会采用后端返回的新令牌对，使 MCP 会话在改密后仍存活。
- 通过 GitHub OAuth 创建且没有本地密码的用户无法认证。

## 传输与配置

- `stdio` 通过标准输入输出服务本地 MCP host，日志只写 stderr。
- `http` 以无状态模式提供 streamable-http 传输，默认监听 `127.0.0.1:8973/mcp`。配置了 `--http-token` 时以常量时间比较的 bearer 校验强制执行；未配置令牌时监听默认停留在环回地址，是否暴露由部署者决定。静态 bearer 是 v1 的保护手段，没有 MCP 原生 OAuth。
- CLI 使用 `urfave/cli/v2`，有两个子命令；urfave v2 不会把应用级 flag 传给子命令，因此每个子命令各自重复 flag 并绑定到 `MARKPOST_MCP_*` 环境变量。

| Flag                   | 环境变量                  | 默认值                   | 含义                               |
| ---------------------- | ------------------------- | ------------------------ | ---------------------------------- |
| `--url`                | `MARKPOST_MCP_URL`        | —（必填）                | 实例基址                           |
| `--toolsets`           | `MARKPOST_MCP_TOOLSETS`   | `posts,delivery,account` | 启用的工具集（逗号分隔，或 `all`） |
| `--read-only`          | `MARKPOST_MCP_READ_ONLY`  | false                    | 移除全部写工具                     |
| `--addr`（http）       | `MARKPOST_MCP_HTTP_ADDR`  | `127.0.0.1:8973`         | HTTP 监听地址                      |
| `--path`（http）       | `MARKPOST_MCP_HTTP_PATH`  | `/mcp`                   | HTTP 端点路径                      |
| `--http-token`（http） | `MARKPOST_MCP_HTTP_TOKEN` | —                        | 客户端必须出示的 bearer 令牌       |

## 测试

三层：

- 单元测试：REST 客户端针对记录请求的 `httptest` 假后端做契约测试（登录、刷新、重试序列、查询构造、错误映射）；每个工具都通过内存 MCP 会话覆盖成功与失败路径。
- 工具快照：`mcp/internal/tools/testdata/tools.json` 锁定工具面；任何变更都是一次经过评审的刻意 diff，用 `go test ./internal/tools -run TestToolSnapshot -update` 重新生成。
- E2E：位于 `--tags e2e` 构建标签之后的 `mcp/e2e`：启动 PostgreSQL testcontainer，构建并运行带迁移与种子 admin 的真实后端，通过 stdio 启动真实的二进制，并用 SDK 客户端驱动每个工具集。

## 分发

发布标签会在 GitHub release 附上交叉编译的二进制（linux 与 darwin 的 amd64、arm64，以及 windows amd64，禁用 CGO），并发布由 `mcp/Dockerfile` 构建的独立多架构 `jukanntenn/markpost-mcp` Docker 镜像，该镜像提供 `http` 传输。`go install github.com/jukanntenn/markpost/mcp/cmd/markpost-mcp@latest` 可从源码安装；发布工作流同时构建两个镜像（见 [docker.zh.md](docker.zh.md)）。
