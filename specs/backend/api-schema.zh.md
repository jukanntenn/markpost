# API Schema

[English](api-schema.md) | 中文

本文档是 markpost REST API 的端点参考（每路由的请求 / 响应字段）。设计规范（URL 命名、HTTP 方法语义、状态码、列表格式、认证模型、限流）见 [api-design.md](../api-design.zh.md)；错误响应格式见 [error-handling.zh.md](./error-handling.zh.md)；认证流程见 [auth.md](../auth.zh.md)。

Base path: `/api/v1`

<a id="conventions"></a>

## 约定

- 认证请求需 header：`Authorization: Bearer <jwt_token>`
- 错误响应统一 JSON 结构，见 [error-handling.zh.md](./error-handling.zh.md)
- 列表响应包裹对象：`{ items, total, page, limit, total_pages }`
- 状态码：200 查询 / 201 创建 / 204 删除 / 400 格式错 / 422 校验错 / 401 未认证 / 403 无权限 / 404 不存在 / 429 限流

---

<a id="health-check"></a>

## 健康检查

| Method | Path      | Auth | Description                                                              |
| ------ | --------- | ---- | ------------------------------------------------------------------------ |
| GET    | `/health` | —    | 存活：进程在服务，恒 200                                                 |
| GET    | `/ready`  | —    | 就绪：驱动层数据库往返。进程活着但不适合服务（DB 不可达 / 池耗尽）时 503 |

**Response**（`/health`）：`{ "status": "ok" }` ·（`/ready`）：`{ "status": "ready" }` 或 503 `{ "status": "unavailable" }`

---

<a id="oauth"></a>

## OAuth

| Method | Path           | Auth | Description                                     |
| ------ | -------------- | ---- | ----------------------------------------------- |
| GET    | `/oauth/url`   | —    | 获取 GitHub OAuth 授权 URL（含 PKCE challenge） |
| POST   | `/oauth/login` | —    | 使用 GitHub OAuth code + state 登录             |

<a id="get-oauthurl"></a>

### GET /oauth/url

**Response**: `{ url, state }`

`url` 是完整的 GitHub 授权 URL（含 state 和 PKCE code_challenge）。state 和 verifier 已存在后端 ristretto（TTL 10min）。

<a id="post-oauthlogin"></a>

### POST /oauth/login

**Request body**: `code`, `state`

**Response**: `{ user, token, refresh_token, expires_in }`

后端校验 state（ristretto，一次性消费）+ PKCE Exchange + 获取 GitHub 用户 + 签发 token 对。详见 [auth.md](../auth.zh.md) §3。

---

<a id="auth"></a>

## Auth

| Method | Path                    | Auth | Description    |
| ------ | ----------------------- | ---- | -------------- |
| POST   | `/auth/login`           | —    | 用户名密码登录 |
| POST   | `/auth/refresh`         | —    | 刷新访问令牌   |
| POST   | `/auth/logout`          | JWT  | 注销登录       |
| POST   | `/auth/change-password` | JWT  | 修改密码       |

<a id="post-authlogin"></a>

### POST /auth/login

**Request body**: `username`, `password`

**Response**: `{ user, token, refresh_token, expires_in }`

<a id="post-authrefresh"></a>

### POST /auth/refresh

**Request body**: `refresh_token`

**Response**: `{ token, refresh_token, expires_in }`

一次性轮转：旧刷新令牌吊销（revoked=true）+ 签发新对。重用检测见 [auth.md](../auth.zh.md) §2.3。

<a id="post-authlogout"></a>

### POST /auth/logout

**Response**: 204 No Content

登出同时黑名单 access token + 吊销该用户刷新令牌（revoked=true）。

<a id="post-authchange-password"></a>

### POST /auth/change-password

**Request body**: `current_password`, `new_password`

密码策略：最小 8 字符，最大 72 字符，不强制复杂度。详见 [auth.md](../auth.zh.md) §4。

**Response**: `{ message }`

---

<a id="post-key"></a>

## Post Key

| Method | Path        | Auth | Description             |
| ------ | ----------- | ---- | ----------------------- |
| GET    | `/post-key` | JWT  | 查询当前用户的 Post Key |

**Response**: `{ post_key, created_at }`

---

---

<a id="me"></a>

## Me

| Method | Path            | Auth | Description              |
| ------ | --------------- | ---- | ------------------------ |
| GET    | `/me`           | JWT  | 当前调用者自己的资料     |
| GET    | `/me/retention` | JWT  | 当前调用者的生效保留策略 |

**Response**（`/me`）：登录响应中的 `user` 对象（`{ id, email, username, name, avatar_url, role, is_active, is_email_verified, vip }`），直接序列化自 auth 中间件每请求重读的用户行 —— 管理端改动（vip、角色、封禁状态）在客户端下次拉取资料时即可见，无需重新登录。

**Response**（`/me/retention`）：`{ posts_days, history_days }` —— 每项为 `0`（永久保留）或整天数；显式按用户覆盖同时决定两个数字，继承则各自回落所在表的全局窗口。

<a id="posts"></a>

## 文章

| Method | Path         | Auth | Description            |
| ------ | ------------ | ---- | ---------------------- |
| GET    | `/posts`     | JWT  | 获取当前用户的文章列表 |
| DELETE | `/posts/:id` | JWT  | 删除当前用户的文章     |

<a id="get-posts"></a>

### GET /posts

**Query params**: `page`、`limit`（默认 20，上限 100）

**Response**: `{ items: [{ id, qid, title, kind, sender_name, sender_address, created_at }], total, page, limit, total_pages }`

`kind` 取 `markdown` 或 `email`。`sender_name` 与 `sender_address` 仅邮件文章带有。

<a id="delete-postsid"></a>

### DELETE /posts/:id

**Response**: 204 No Content

---

<a id="delivery-channels"></a>

## 投递渠道

| Method | Path                     | Auth | Description                         |
| ------ | ------------------------ | ---- | ----------------------------------- |
| GET    | `/delivery/channels`     | JWT  | 获取当前用户的投递渠道列表          |
| POST   | `/delivery/channels`     | JWT  | 创建投递渠道                        |
| PATCH  | `/delivery/channels/:id` | JWT  | 部分更新投递渠道（省略字段 = 不变） |
| DELETE | `/delivery/channels/:id` | JWT  | 删除投递渠道                        |

<a id="post-deliverychannels"></a>

### POST /delivery/channels

**Response**: 201 `{ channel: { id, kind, name, enabled, webhook_url, keywords, created_at, updated_at } }`

**Request body**: `kind`, `name`, `webhook_url`, `keywords`

`keywords` 是可选的过滤表达式（按文章标题过滤）。语法：`,`/`|` = OR，`&` = AND，`!` = NOT，`()` 分组；空 = 总是投递。格式错误返回 422。详见 [keyword-filter.zh.md](./keyword-filter.zh.md)。

<a id="patch-deliverychannelsid"></a>

### PATCH /delivery/channels/:id

**Request body**（部分更新）：`kind`, `name`, `webhook_url`, `keywords`, `enabled`

`keywords` 是部分更新字段：省略 = 不变，传空字符串 = 清除（清除 → 匹配一切）。表达式同样校验，格式错误返回 422。

省略的字段保持原值（PATCH 语义）。详见 [api-design.md](../api-design.zh.md) §2。

**Response**: `{ channel: { ... } }`

<a id="delete-deliverychannelsid"></a>

### DELETE /delivery/channels/:id

**Response**: 204 No Content

---

<a id="delivery-history"></a>

## 投递历史

| Method | Path                | Auth | Description            |
| ------ | ------------------- | ---- | ---------------------- |
| GET    | `/delivery/history` | JWT  | 获取当前用户的投递历史 |

**Query params**: `page`, `limit`

**Response**: `{ items: [...], total, page, limit, total_pages }`

---

<a id="admin"></a>

## 管理端

所有管理员端点要求 JWT 认证 + Admin 角色。

| Method | Path                          | Auth      | Description                                   |
| ------ | ----------------------------- | --------- | --------------------------------------------- |
| GET    | `/admin/users`                | JWT+Admin | 获取全部用户列表                              |
| GET    | `/admin/users/:id`            | JWT+Admin | 用户详情                                      |
| POST   | `/admin/users`                | JWT+Admin | 创建用户                                      |
| PATCH  | `/admin/users/:id/role`       | JWT+Admin | 设置角色                                      |
| PATCH  | `/admin/users/:id/active`     | JWT+Admin | 启用/禁用                                     |
| PATCH  | `/admin/users/:id/vip`        | JWT+Admin | 设置 VIP 荣誉标记                             |
| PATCH  | `/admin/users/:id/retention`  | JWT+Admin | 设置单个用户的历史保留策略                    |
| POST   | `/admin/users/retention/bulk` | JWT+Admin | 为显式 id 列表或全体 VIP 用户批量设置保留策略 |
| POST   | `/admin/retention/impact`     | JWT+Admin | 预览候选策略的删除影响                        |
| GET    | `/admin/retention/defaults`   | JWT+Admin | 全局保留回退窗口                              |
| GET    | `/admin/settings`             | JWT+Admin | 列出运行时设置                                |
| PUT    | `/admin/settings/:key`        | JWT+Admin | upsert 一条运行时设置                         |
| GET    | `/admin/posts`                | JWT+Admin | 获取全部文章列表                              |
| DELETE | `/admin/posts/:id`            | JWT+Admin | 删除任意文章                                  |
| GET    | `/admin/delivery/channels`    | JWT+Admin | 获取全部投递渠道                              |
| GET    | `/admin/delivery/history`     | JWT+Admin | 获取全部投递历史                              |

> delivery 域的 admin 端点嵌套在 `/admin/delivery/` 下，体现资源归属；users / posts 的 admin 端点直接在 `/admin/` 下。详见 [api-design.md](../api-design.zh.md) §1.1。

<a id="get-adminusers"></a>

### GET /admin/users

**Query params**: `page`, `limit`

**Response**: `{ items: [{ id, username, email, role, is_active, created_at }], total, page, limit, total_pages }`

<a id="get-adminposts"></a>

### GET /admin/posts

**Query params**: `page`, `limit`, `search`

**Response**: `{ items: [{ id, qid, title, user_id, username, created_at }], total, page, limit, total_pages }`

<a id="delete-adminpostsid"></a>

### DELETE /admin/posts/:id

**Response**: 204 No Content

<a id="get-admindeliverychannels"></a>

### GET /admin/delivery/channels

**Query params**: `page`, `limit`

**Response**: `{ items: [{ id, name, kind, enabled, user_id, webhook_url, created_at }], total, page, limit, total_pages }`

<a id="get-admindeliveryhistory"></a>

### GET /admin/delivery/history

**Query params**: `page`, `limit`

**Response**: `{ items: [...], total, page, limit, total_pages }`

---

<a id="root-level-endpoints-outside-apiv1"></a>

## 根级端点（/api/v1 之外）

以下端点不在 `/api/v1` 前缀下，是 post-by-email 风格的外部接口。详见 [api-design.md](../api-design.zh.md) §1.4。

| Method | Path         | Auth           | Description            |
| ------ | ------------ | -------------- | ---------------------- |
| POST   | `/:post_key` | PostKey 中间件 | 通过 Post Key 创建文章 |
| GET    | `/:id`       | —              | 渲染文章，或返回其来源 |

<a id="post-post_key"></a>

### POST /:post_key

认证方式：URL 路径中的 `post_key` 由中间件校验（解析到 user）。

**Request body**（Markdown 文章）: `title`, `body`（Markdown）。`kind` 可以省略、为 `null` 或为 `markdown`。

**Request body**（邮件文章）: `{ "kind": "email", "raw": "<base64 编码的 RFC 5322 邮件>", "notify_type": "info|success|warning|failure" }`——`notify_type` 可选，默认 `info`。不带 `kind` 的请求，其校验方式与 post kind 出现之前完全相同。

**Response**: 201 `{ id }`

邮件文章——请求形态、校验错误、渲染与飞书卡片——规定于 [email-posts.zh.md](./email-posts.zh.md)。

<a id="get-id"></a>

### GET /:id

**Query params**: `format` — 传 `raw` 返回文章的来源：Markdown 文章为其 Markdown，邮件文章为其存储的邮件（`message/rfc822` 附件，`<qid>.eml`）。否则返回 HTML 页面。

---

<a id="references"></a>

## 参考

- [api-design.md](../api-design.zh.md) — API 设计规范（URL / 方法 / 状态码 / 列表 / 认证 / 限流）
- [error-handling.zh.md](./error-handling.zh.md) — 错误响应格式
- [auth.md](../auth.zh.md) — 认证流程
- [keyword-filter.zh.md](./keyword-filter.zh.md) — 关键词过滤表达式语法
