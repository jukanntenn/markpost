# OpenID Connect 登录

[English](oidc.md) | 中文

通过 OpenID Connect 提供商——Pocket ID、Authentik、Keycloak——使用提供商自己的凭据登录 markpost（Pocket ID 为 passkey）。本页负责启用提供商、markpost 校验什么，以及提供商身份如何成为 markpost 账号；共用的跳转机制（state、PKCE、回调页）归 [auth.zh.md](auth.zh.md) 负责，本页只拥有 OpenID Connect 新增的部分。

## 启用提供商

在提供商处把 markpost 注册为客户端，回调 URL 填 `{public_url}/auth/callback`，然后在 `[oauth.oidc]` 中同时设置三个键：`issuer_url`、`client_id`、`redirect_url`（每个键的说明见 [config.example.toml](../backend/config.example.toml)）。markpost 在首次登录时从 `{issuer_url}/.well-known/openid-configuration` 读取提供商的端点，并在进程生命周期内保留该文档；提供商在启动时不可达不会阻塞启动。登录按钮显示 `provider_name`；未设置时页面显示通用的 OpenID Connect 标签。`client_secret` 为空时 markpost 是公开客户端，仅凭 PKCE 认证。

提供商侧的两项设置决定能否通过按钮登录：客户端必须允许应登录的用户（Pocket ID 客户端初始不允许任何组），并且必须授予 `scope=openid profile email`。

## markpost 校验什么

code 流程由后端自行完成；浏览器只负责跳转。每次登录都校验：

- **state** 由本实例为该提供商签发且只能消费一次；GitHub 的 state 不能完成 OpenID Connect 回调，反之亦然。
- **issuer**：ID token 的 `iss` 声明必须等于配置的 `issuer_url`。提供商向回调回传 `iss` 参数时（RFC 9207），它必须指向同一 issuer；指向他方的回调在交换 code 之前即被拒绝。
- **ID token 签名**对照提供商公布的密钥集（仅 RS256 与 ES256；token 指向未知密钥时重新拉取密钥集，因此密钥轮换会在下一次登录被采纳）、其有效期，以及 `aud` 包含客户端 ID。
- **nonce** 绑定到本次登录的 state，使一次登录签发的 token 无法在另一次登录中重放。
- **userinfo 的 subject** 等于 ID token 的 `sub`（提供商公布 userinfo 端点时）。

任一校验失败返回 401 `oidc_id_token_invalid`；提供商不可达返回 502 `oidc_discovery_failed`，且绝不阻塞密码登录。

发现文档取到一次即缓存，因此提供商之后宕机时 markpost 察觉不到：浏览器被送往提供商，看到的是浏览器自己的无法访问页面。提供商恢复后，下一次登录无需重启 markpost 即可成功。

## 账号映射

身份是 `(issuer, subject)` 对；`sub` 不透明且稳定，用户名则不然。某个身份的首次登录按以下顺序解析账号：

1. 已绑定到该对的账号——之后的每次登录。
2. 在 `link_by_email` 开启（默认）时，持有相同邮箱的已有账号——仅当提供商报告 `email_verified: true`。已绑定到其他提供商身份的账号绝不重新绑定；变的是邮箱，不是身份。
3. 否则新建账号：用户名取 `preferred_username`，其次邮箱的本地部分，再次 `user-<sub>`，并归约为字母、数字与 `. _ -`；用户名已被无关账号占用时加 `-2`、`-3` 后缀，邮箱已被其他账号持有时不写入而不是让登录失败。

Pocket ID 在其 `EMAILS_VERIFIED` 设置或每用户标志另有说明之前报告 `email_verified: false`，因此在 Pocket ID 默认设置下，提供商账号与同邮箱的密码账号彼此独立。提供商账号没有密码；之后在设置页设置密码可同时保留两种登录方式。VIP 授予策略是 GitHub 登录的奖励，不适用。

## 登出

登出只结束 markpost 会话。提供商的会话保留，因此下一次登录无需 passkey 即可完成；共享的登录提供商还服务于其他应用，markpost 不会替它们结束会话。

## 错误处理矩阵

| 失败                                                        | HTTP / 错误码                    | 用户可见行为                                |
| ----------------------------------------------------------- | -------------------------------- | ------------------------------------------- |
| 文档尚未缓存（启动后的首次登录）或在 token 阶段提供商不可达 | 502 `oidc_discovery_failed`      | "无法连接登录提供商" 提示 → `/login`        |
| token 端点拒绝 code                                         | 401 `oauth_exchange_failed`      | "授权失败" 提示 → `/login`                  |
| 回调的 `iss` 指向另一个 issuer                              | 401 `invalid_state`              | "登录会话已过期" → `/login`                 |
| ID token 校验失败（issuer、audience、nonce、签名、有效期）  | 401 `oidc_id_token_invalid`      | "登录提供商返回了无效的身份信息" → `/login` |
| userinfo 不可达或指向另一个 subject                         | 502 `oidc_user_fetch_failed`     | "无法从登录提供商获取账号信息" → `/login`   |
| 用户在提供商处拒绝授权                                      | 提供商回传 `error=access_denied` | 安静的 `/login`，无提示                     |
| 提供商账号在 markpost 中被停用                              | 403 `user_disabled`              | "账号已被停用" 提示 → `/login`              |
| 未配置提供商                                                | 409 `oidc_not_configured`        | 页面不会触达：按钮不渲染                    |

## 参考

- [auth.zh.md](auth.zh.md) — state、PKCE、回调页、共用错误契约
- [api.zh.md](api.zh.md) — `/oauth/*` 路由
- [frontend.zh.md](frontend.zh.md) — 登录页与回调路由
