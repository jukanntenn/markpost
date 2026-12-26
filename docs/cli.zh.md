# markpost CLI

[English](cli.md) | 中文

`markpost` 是每个配置文件对应一台 markpost 服务器的独立 CLI（命令行界面）客户端：会话、发布与 API 透传，面向人类与 AI（人工智能）agent（智能体）。它是位于 `cli/` 的独立 Go 模块（`markpost/cli`），从不导入后端；用法见 [`cli/README.zh.md`](../cli/README.zh.md)，决策理由见[决策记录](../.agents/rfcs/implemented/feature/2026-09-03-standalone-agent-cli.zh.md)。

## 范围与技术栈

- 框架：`urfave/cli/v2`（与后端相同）；flag 位于位置参数之前。
- gh 风格的结构：惰性依赖 `Factory`（`internal/cliapp`）、可注入的 `IOStreams`（`internal/iostreams`）、带 401 → 刷新 → 重试一次核心的强类型 REST 客户端（`internal/api`）；传输类型手工镜像服务端 DTO，`internal/cmd` 中的 `Main` 负责错误打印与退出码。

## 命令

| 命令                       | 作用                                                                                     | 认证            |
| -------------------------- | ---------------------------------------------------------------------------------------- | --------------- |
| `auth login`               | 密码（flag、提示输入、`--password-stdin`）或 `--token`；存储会话                         | —               |
| `auth status`              | 会话与过期时间；通过 `/api/v1/me/retention` 校验                                         | 可选            |
| `auth token`               | 打印令牌                                                                                 | 会话            |
| `auth logout`              | 尽力在服务端撤销，清除本地凭据，保留服务器设置                                           | 会话            |
| `posts create`             | markdown（`--file <path \| ->`、参数、标准输入）；打印 URL；`--json` → `{qid, url}`      | post key 或会话 |
| `posts list`               | 表格或 `--json`；`--search` / `--page` / `--limit`                                       | 会话            |
| `posts view <qid>`         | `--format raw`（默认）、`html`、`url`                                                    | —（公开路由）   |
| `posts delete <qid>`       | 非交互时必须带 `--yes`；在 TTY 上会提示确认                                              | 会话            |
| `post-key show` / `rotate` | 打印 post key；rotate 立即使旧 key 失效                                                  | 会话            |
| `api <endpoint>`           | 相对路径挂在 `/api/v1` 下，绝对路径原样使用；`-X`、`--input <file \| ->`；响应体原样输出 | 有会话时附带    |
| `status`                   | 健康、就绪、版本；`--json`                                                               | —               |
| `config get/set`           | 本地键：`server`                                                                         | —               |
| `version`                  | CLI 版本                                                                                 | —               |

## 会话与配置

- `config.toml` 的解析顺序为 `$MARKPOST_CONFIG_DIR` > `$XDG_CONFIG_HOME/markpost` > `~/.config/markpost`；以原子方式写入（文件 0600、目录 0700），保存服务器、身份、令牌与过期时间。
- 环境变量：`MARKPOST_SERVER`（同时是 `--server` flag 的环境变量）、`MARKPOST_TOKEN`（无刷新；401 即终止）、`MARKPOST_POST_KEY`。
- 优先级：`--server` > `MARKPOST_SERVER` > 已存服务器；`MARKPOST_TOKEN` > 已存令牌；已存会话只提供给其所属服务器。
- 带已存 refresh token 的 401 会刷新一次、持久化新令牌对并重试；`auth login --token` 会先校验令牌再存储。

## 输出与退出码

- 结果输出到 stdout；诊断与提示输出到 stderr。`--json` 在管道中为紧凑格式、在 TTY 上为缩进格式；提示要求两个流都是终端：非交互调用方只会收到 flag 错误。
- 退出码沿用 gh：`0` 成功、`1` 失败、`2` 取消、`4` 认证（会打印登录提示）。
- agent 检测（`internal/agentenv`，沿用 gh 的环境变量约定，优先 `AI_AGENT`）会把用法错误升级为完整应用帮助，并在 User-Agent 后追加 `Agent/<name>`。

## 测试

- 单元测试（`go test ./...`）：针对 `internal/testserver` 共享的 httptest 假后端断言精确输出；命令测试在进程内运行整个应用。
- 验收测试（`go test -tags acceptance ./acceptance`）：针对真实服务器执行编译后的二进制（需要 `MARKPOST_E2E_BASE_URL`、`MARKPOST_E2E_USERNAME`、`MARKPOST_E2E_PASSWORD`，缺失则跳过）；其中包含一段等待，因为同一秒内登出再登录会使重新签发的令牌被加入黑名单。
