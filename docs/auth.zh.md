# 认证

[English](auth.md) | 中文

本文定义 markpost 端到端的认证：双 JWT、令牌版本失效、刷新令牌轮转与重用检测、GitHub OAuth 与 OpenID Connect 同页重定向流程、密码登录与账号锁定、会话管理、post key 轮转以及登出。前端令牌存储与自动刷新由 [frontend.zh.md](frontend.zh.md) 负责；API 错误体结构由 [errors.zh.md](errors.zh.md) 负责。

## JWT（HS256 双令牌）

### 概览

| 令牌类型 | 用途           | 签名密钥                          | 默认有效期    | 传输方式                        |
| -------- | -------------- | --------------------------------- | ------------- | ------------------------------- |
| 访问令牌 | API 请求认证   | `jwt.access_signing_key`（独立）  | 24h           | `Authorization: Bearer <token>` |
| 刷新令牌 | 换取新访问令牌 | `jwt.refresh_signing_key`（独立） | 720h（30 天） | 请求体字段                      |

两个令牌用各自独立的 HMAC 密钥签名，互不通用：访问令牌无法通过刷新校验，刷新令牌也无法通过访问校验。

### Claims

访问令牌携带 `user_id`、`email`、`username`、`role` 和 `tv`（签发时用户的 `token_version`），以及注册的 `exp`、`iat`、`nbf` claims。刷新令牌携带 `user_id`、`role` 和 `tv`，以及 `exp`、`iat` 和随机 `jti`（JWT ID）。`jti` 是 16 字节随机值的十六进制编码，使同一用户同一秒签发的两对令牌哈希为不同值——一次性轮转依赖 `token_hash` 唯一约束。

### 安全硬化

- 解析时用 `jwt.WithValidMethods` 锁定 HS256，防 `alg:none` 与算法混淆攻击。
- 解析时用 `jwt.WithExpirationRequired` 要求 `exp` claim；缺少它的令牌被拒绝。
- 两个签名密钥都是必填配置字段。[`backend/config.example.toml`](../backend/config.example.toml) 说明了如何生成长随机值（至少 32 字符），以及两种令牌类型使用不同密钥。

### 访问令牌黑名单

登出时把访问令牌的 SHA-256 哈希存入 `token_blacklist`，TTL 等于令牌的剩余有效期。`AuthWithBlacklist` 在每次请求时检查该哈希，并以 401 `invalid_token` 拒绝黑名单令牌。记录随令牌一同过期，定期清理删除过期行，因此 24h 访问令牌加黑名单的组合避免了服务端会话。

## 令牌版本失效

`users.token_version`（bigint，默认 0）是唯一的失效原语，以 `tv` claim 嵌入两种令牌。`AuthWithBlacklist` 在每次请求时重新读取用户行，并在以下情况拒绝请求：用户不存在（401 `invalid_token`）、用户未激活（403 `user_disabled`）、令牌的 `tv` 与当前 `token_version` 不一致（401 `invalid_token`）。刷新遇到 `tv` 不一致时以 401 `invalid_token` 拒绝并吊销提交的刷新令牌。

以下操作会递增 `token_version`：改密、admin 重置密码、admin 改角色、禁用用户、admin 强制下线（同时吊销全部刷新令牌）。重新启用用户不递增，因为令牌在禁用时已经失效。改密还会吊销全部刷新令牌并返回新令牌对，客户端无需重新认证即可继续。

## 刷新令牌轮转与重用检测

### 一次性轮转

1. 对提交的令牌求哈希，查询有效行（`revoked = false`）。
2. 若该行已过期，吊销它并以 401 `invalid_token` 拒绝。
3. 读取用户并校验令牌的 `tv` 与用户 `token_version` 一致；不一致则吊销该令牌并以 401 `invalid_token` 拒绝。
4. 软吊销已消费的令牌，然后签发并持久化新的访问 + 刷新令牌对。签发令牌对走与密码登录相同的登录完成逻辑，因此未激活用户会以 403 `user_disabled` 被拒绝，新的刷新行以哈希形式存储。

### 软标记吊销

| 字段         | 类型        | 默认  | 说明                                |
| ------------ | ----------- | ----- | ----------------------------------- |
| `revoked`    | bool        | false | true 表示令牌已吊销（用于重用检测） |
| `revoked_at` | timestamptz | NULL  | 吊销发生时间（驱动宽限窗口判定）    |

吊销写入 `revoked = true` 并落 `revoked_at`，不做物理删除，使该行保留下来供重用检测使用。`revoked_at` 为 NULL 的已吊销行走严格重用路径。过期行由定期清理回收，与吊销状态无关。

### 重用检测

已被吊销的刷新令牌被再次提交即为重放。在 30 秒轮换宽限窗口内（`refreshGraceWindow`，auth 服务中的常量），重放以 401 `invalid_token` 被拒绝，但该用户其余刷新令牌保持不动，并以 info 级别记录令牌哈希。超出窗口——或 `revoked_at` 为 NULL——则判定令牌被盗用：吊销该用户的所有刷新令牌，以 401 `invalid_token` 拒绝请求，并以 warn 级别记录盗窃告警。哈希匹配不到任何行属于普通无效（401 `invalid_token`）。

每次重放无论窗口内外都会被检测并拒绝；窗口内重放不会造出任何凭证，窃取者一无所获。宽限窗口存在的原因是：标签页可能在服务端轮转完成与写入 localStorage 之间死亡，而共享的 localStorage 会让下一次重放看起来像盗窃，从而在所有设备上把用户登出（[宽限窗口 RFC](../.agents/rfcs/implemented/feature/2026-09-03-refresh-token-rotation-grace-window.zh.md)）。

### 查询规则

- `GetRefreshToken`：`token_hash = ? AND revoked = false`（只返回有效令牌）。
- `IsRefreshTokenRevoked`：`token_hash = ? AND revoked = true`。
- `GetRevokedRefreshToken`：`token_hash = ? AND revoked = true`（读取 `user_id` 与 `revoked_at`）。
- `RevokeRefreshToken`、`RevokeAllByUserID`、`RevokeRefreshTokenByID`：软吊销（`revoked = true`、`revoked_at = now()`）；按 ID 的变体在给出用户 ID 时限定所有者，没有匹配的有效行时返回 not-found。
- `ListByUserID`：该用户的全部刷新令牌，按时间倒序（会话列表）。

## OAuth（GitHub）：同页重定向

### 交互模式

登录采用同页重定向而非弹窗：浏览器跳转到 GitHub 授权页，并在同一页面会话中回到 `/auth/callback`。没有第二个窗口，也没有跨窗口通信，失败分支在同一上下文中渲染，标准浏览器导航在移动端同样可用。代价是一次整页跳转，对低频的登录操作而言无感。

### 完整流程

1. 用户点击 GitHub 登录；前端调用 `GET /api/v1/oauth/url`。
2. 后端生成 20 字节随机 state（base64url）和 PKCE verifier，将 `state → {Verifier, CreatedAt}` 以 10 分钟 TTL 存入 ristretto，用 S256 challenge 构造 GitHub 授权 URL，并返回 `{ url, state }`。
3. 前端把期望的 state 存入 `sessionStorage`，并将页面导航到返回的 URL。
4. 用户在 GitHub 上登录并授权。
5. GitHub 携带 `code` 与 `state` 重定向到 `/auth/callback`；用户拒绝授权时携带 `error`。
6. 回调页把返回的 state 与存储值比对，清除存储值，并向 `POST /api/v1/oauth/login` 提交 `{ code, state }`；任何失败都导航回 `/login`。
7. 后端消费 state（一次性查询），用存储的 verifier 交换 code，获取 GitHub 资料与邮箱，查找或创建用户，并签发令牌对。
8. 前端保存令牌对与用户信息，并导航到仪表盘。

当运行时设置启用 GitHub 登录 VIP 授予策略时，每次 GitHub 登录都会幂等地把用户设为 `vip = true`；读取设置失败会跳过授予，绝不阻塞登录（[VIP 授予 RFC](../.agents/rfcs/implemented/feature/2026-08-23-github-login-vip-grant-strategy.zh.md)）。

### State 校验与 PKCE

| 层               | 存储           | 职责                                                                 |
| ---------------- | -------------- | -------------------------------------------------------------------- |
| 后端（主防线）   | ristretto 缓存 | 生成时把 state 与 verifier 同存；`/oauth/login` 校验匹配并一次性消费 |
| 前端（二次校验） | sessionStorage | 存储 `/oauth/url` 返回的 state；在回调时比对                         |

state 条目保存 verifier、创建时间以及签发它的 provider（OpenID Connect 还附带 nonce，见 [oidc.zh.md](oidc.zh.md)），因此一个 state 只能在签发它的 provider 那里完成。oauth2 库既不校验 state 也不强制 PKCE——两者都是应用层职责。PKCE 叠加在 state 之上：verifier 永不离开服务端（与 state 同存，不进 URL），授权 URL 携带 S256 challenge，交换时发送 verifier 供 GitHub 校验 `SHA256(verifier) === challenge`。state 缺失、不匹配、过期或已被消费都返回 401 `invalid_state`。

### redirect_uri 与回调路由

GitHub OAuth App 把 `https://<your-domain>/auth/callback` 注册为 `redirect_uri`。每个提供商都回到同一个前端路由 `/auth/callback`；该路由自己掌管跳转，并位于 `(auth)` 路由组之外，因此没有守卫会覆盖目标页面。发起登录时所选的 provider 决定回调把 code 与 state 提交到哪里：GitHub 提交到 `/oauth/login`，[OpenID Connect 提供商](oidc.zh.md)提交到 `/oauth/oidc/login`。回调页行为由 [frontend.zh.md](frontend.zh.md) 负责。

### 错误处理矩阵

| 失败场景                   | 检测点                                 | HTTP / 错误码                                 | 用户可见行为                               |
| -------------------------- | -------------------------------------- | --------------------------------------------- | ------------------------------------------ |
| 用户拒绝授权               | GitHub 重定向带 `?error=access_denied` | 回调前端                                      | 提示“授权已取消”→ `/login`                 |
| 前端 state 不匹配          | 回调 state 与 sessionStorage 不同      | 回调前端                                      | 提示“登录状态异常，请重试”→ `/login`       |
| 后端 state 不匹配或过期    | ristretto 查不到该 state               | `/oauth/login` 401 `invalid_state`            | 提示“登录超时，请重试”→ `/login`           |
| state 重放                 | state 已被消费（一次性使用）           | `/oauth/login` 401 `invalid_state`            | 同上                                       |
| PKCE 校验失败              | 交换时 verifier 不匹配                 | `/oauth/login` 401 `oauth_exchange_failed`    | 提示“授权验证失败”→ `/login`               |
| GitHub 交换失败            | token endpoint 拒绝                    | `/oauth/login` 401 `oauth_exchange_failed`    | 同上                                       |
| 获取 GitHub 用户信息失败   | GitHub API 调用失败                    | `/oauth/login` 502 `github_user_fetch_failed` | 提示“无法获取 GitHub 账户信息”→ `/login`   |
| code 缺失或格式错误        | 回调 query 无 code                     | 回调前端                                      | 提示“授权回调无效”→ `/login`               |
| 用户关闭 GitHub 页面或返回 | 没有回调发生                           | 前端无感知                                    | 用户回到登录页重新点击；不存在卡在等待状态 |
| 网络中断                   | `POST /oauth/login` 请求失败           | 回调前端 catch                                | 提示“网络错误，请重试”；停留在回调页       |

## 密码登录

### 哈希

密码使用 `bcrypt.DefaultCost`（10）的 bcrypt 哈希。盐由内部用 `crypto/rand` 生成；校验采用常量时间比较，不匹配返回 `ErrMismatchedHashAndPassword`。

### 密码策略

| 约束     | 值      | 理由                                   |
| -------- | ------- | -------------------------------------- |
| 最小长度 | 8 字符  | 长度比复杂度更重要                     |
| 最大长度 | 72 字符 | bcrypt 字节上限                        |
| 复杂度   | 不强制  | 强制字符类别会促使用户使用可预测的替换 |

长度校验同时按字符（rune）和字节计数：字符数少于 8，或字符数、字节长度任一超过 72，密码即不通过，因此多字节字符无法在字符数看似合规时越过 bcrypt 的 72 字节处理上限。改密会预检策略并返回 422 `password_too_short` 或 `password_too_long`，而不是笼统的校验错误。同一策略也约束启动时的初始管理员密码（违规时服务器启动失败）、admin 创建用户以及 `reset-password` CLI。

### 登录锁定

失败的密码登录按用户名在内存中计数：连续 5 次失败锁定账号 15 分钟（auth 服务中的 `maxLoginAttempts` 与 `lockDuration`）。锁定期间，任何登录——即使密码正确——都返回 429 `account_locked`，消息带剩余分钟数，响应头带以秒计的 `Retry-After`；锁定期内失败计数不增长。登录成功或锁定到期会清零计数。该追踪器位于进程内，因此假设单实例部署，重启即重置。它与按 IP 的登录限流器相互独立（[rate-limiting.zh.md](rate-limiting.zh.md)）。

## 会话管理与 post key

### 会话

刷新令牌行就是用户的会话。`GET /api/v1/auth/sessions` 按时间倒序列出调用者的刷新令牌，返回 `{ sessions }`；`DELETE /api/v1/auth/sessions/:token_id` 吊销一条属于调用者的会话；`DELETE /api/v1/auth/sessions` 吊销全部刷新令牌，同时让当前访问令牌存活至过期。`/admin/users/:id/sessions` 与 `/admin/sessions/:token_id` 下的 admin 端点列出并吊销同一批行。单会话吊销只匹配有效行，没有匹配时返回 404 `not_found`。

### Post key 轮转

`GET /api/v1/post-key` 返回调用者当前的 post key 与账号创建时间。`POST /api/v1/post-key/rotate` 用新生成的唯一 key 替换它并返回 `{ post_key }`；旧 key 立即无法解析。PostKey 中间件也会以 403 `user_disabled` 拒绝被禁用用户的 key。

## 登出

| 令牌     | 登出操作                                                                                |
| -------- | --------------------------------------------------------------------------------------- |
| 访问令牌 | SHA-256 哈希存入 `token_blacklist`，TTL 等于剩余有效期；此后 `AuthWithBlacklist` 拒绝它 |
| 刷新令牌 | 该用户的每个刷新令牌都被软吊销（`RevokeAllByUserID`）                                   |

登出时吊销刷新令牌，防止残留的刷新令牌在访问令牌过期后重新获得访问权限。登出容忍已过期的访问令牌（其 claims 仍能识别用户）并返回 200 与消息；没有访问令牌时为空操作。

## 认证错误码

| ErrCode                  | Value                      | HTTP | 场景                                                              |
| ------------------------ | -------------------------- | ---- | ----------------------------------------------------------------- |
| `ErrInvalidCredentials`  | `invalid_credentials`      | 401  | 用户名或密码错误                                                  |
| `ErrInvalidPassword`     | `invalid_password`         | 401  | 改密时当前密码错误                                                |
| `ErrUserDisabled`        | `user_disabled`            | 403  | 账号被禁用（登录、刷新完成、JWT 中间件、PostKey 中间件）          |
| `ErrInvalidToken`        | `invalid_token`            | 401  | 无效、过期、黑名单或已吊销的令牌；`tv` 不一致；刷新重放           |
| `ErrInvalidPostKey`      | `invalid_post_key`         | 403  | post key 缺失或无法解析                                           |
| `ErrMissingState`        | `missing_state`            | 400  | `/oauth/login` 请求缺少 state 参数                                |
| `ErrMissingCode`         | `missing_code`             | 400  | `/oauth/login` 请求缺少 code 参数                                 |
| `ErrInvalidState`        | `invalid_state`            | 401  | state 不匹配、过期或重放                                          |
| `ErrOAuthExchangeFailed` | `oauth_exchange_failed`    | 401  | PKCE 校验或 GitHub 令牌交换失败                                   |
| `ErrGitHubUserFetch`     | `github_user_fetch_failed` | 502  | 获取 GitHub 用户资料失败（上游故障）                              |
| `ErrAccountLocked`       | `account_locked`           | 429  | 连续 5 次失败后账号锁定；消息带剩余分钟数，响应头带 `Retry-After` |
| `ErrPasswordTooShort`    | `password_too_short`       | 422  | 新密码少于 8 字符                                                 |
| `ErrPasswordTooLong`     | `password_too_long`        | 422  | 新密码超过 72 字符或 72 字节                                      |

错误码定义在 `backend/internal/service/auth/errors.go`；OpenID Connect 的错误码列在 [oidc.zh.md](oidc.zh.md)。

## 参考

- [api.zh.md](api.zh.md) —— 端点约定与认证路由类别
- [errors.zh.md](errors.zh.md) —— 错误响应格式与错误码组织
- [rate-limiting.zh.md](rate-limiting.zh.md) —— 登录与 API 限流器
- [oidc.zh.md](oidc.zh.md) —— OpenID Connect 登录：提供商配置、令牌校验、账号映射
- [frontend.zh.md](frontend.zh.md) —— 令牌存储、自动刷新、回调页
