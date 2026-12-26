# 配置

[English](configuration.md) | 中文

markpost 在启动时加载一份 TOML 配置。[`backend/config.example.toml`](../backend/config.example.toml) 是键参考——每个键、默认值、环境变量以及 `[REQUIRED]`/`[OPTIONAL]` 标记；本文负责加载规则。

## 文件与优先级

文件格式为 TOML。服务器读取 `--config` / `-c` 给出的路径；显式指定的路径不存在会导致启动失败。未传该标志时，服务器在二进制旁边的 `./config.toml` 查找，默认文件缺失不算错误：内置默认值加环境变量本身就是完整的配置来源。

优先级从高到低：环境变量 > TOML 文件 > 内置默认值。配置每个进程只加载一次（`sync.Once`），合并结果在服务器启动前校验；任何校验失败都会带着错误中止启动。

## 环境变量

- 前缀为 `MARKPOST_`；双下划线 `__` 分隔嵌套键：`server.port` → `MARKPOST_SERVER__PORT`，`oauth.github.client_id` → `MARKPOST_OAUTH__GITHUB__CLIENT_ID`。
- TOML 键为 `snake_case`；环境变量为大写蛇形：`post_key_length` → `MARKPOST_POST_KEY_LENGTH`。
- 时长值在 TOML 与环境变量中都接受 Go duration 字符串（`300ms`、`5s`、`1.5h`、`24h`、`720h`）；有效单位为 `ns`、`us`/`µs`、`ms`、`s`、`m`、`h`。
- 数组字段（`trusted_proxies`、`allow_origins`、`allow_headers`、`expose_headers`）通过 TOML 配置；用环境变量覆盖它们并不实用。

## 校验

`backend/internal/config` 中的配置结构体带有 `go-playground/validator` 标签，在所有层合并之后运行。使用的标签有：`required`（非空）、`gte=N`（最小值）、`oneof=...`（封闭集合，如数据库驱动）、`omitempty`（为空时跳过）、`url`（合法 URL）以及 `timezone`（合法 IANA 时区名，如 `UTC` 或 `Asia/Shanghai`）。

[`backend/config.example.toml`](../backend/config.example.toml) 为每个键提供行内文档：描述、`[REQUIRED]`/`[OPTIONAL]` 标记、`Env:`、`Default:`、约束与安全警告。只有两个 JWT 签名密钥是未注释的必填字段——需要替换的占位值——其余每个键都以默认值注释掉。
