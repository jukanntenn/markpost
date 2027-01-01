# API 设计

[English](api.md) | 中文

markpost 在 `/api/v1` 下提供 REST API，风格对齐 [GitHub REST API](https://docs.github.com/rest)。路由与各端点的请求/响应字段不在本文重述：生成的 Swagger 文档 [`backend/docs/swagger.json`](../backend/docs/swagger.json) 是权威目录，`debug = true` 时交互式 UI 由 `/swagger` 提供。本文只负责 Swagger 表达不了的约定：URL 形态、方法与状态码语义、列表包裹结构、认证类别，以及指向错误与限流契约的边界。

## URL 设计

| 模式           | 规则          | 示例                                                                                                                      |
| -------------- | ------------- | ------------------------------------------------------------------------------------------------------------------------- |
| 集合           | 复数名词      | `/posts`、`/delivery/channels`、`/admin/users`                                                                            |
| 单例 / 服务    | 单数名词      | `/post-key`、`/health`、`/oauth`、`/auth`                                                                                 |
| 嵌套           | 表达从属关系  | `/delivery/channels/:id`、`/admin/delivery/channels`                                                                      |
| admin 命名空间 | `/admin` 前缀 | delivery 域的管理端点嵌套在 `/admin/delivery/*` 下                                                                        |
| 功能端点       | 动词命名空间  | `/auth/*`（login、refresh、logout、change-password、sessions）、`/oauth/*`（providers、url、login、oidc/url、oidc/login） |

每个路径段都是 kebab-case（`/post-key`、`/change-password`）。REST API 通过路径版本化，位于 `/api/v1` 下；破坏性修订将使用 `/api/v2`。

### 根级路由

| 方法 | 路径         | 用途                                                                                                                 |
| ---- | ------------ | -------------------------------------------------------------------------------------------------------------------- |
| POST | `/:post_key` | 外部投递创建文章；URL 路径中的 post key 经 PostKey 中间件完成认证                                                    |
| GET  | `/:id`       | 将文章渲染为 HTML，或用 `?format=raw` 返回其源内容——Markdown 文章返回 Markdown，邮件文章以 `.eml` 附件返回存储的消息 |

这些路由位于 `/api/v1` 之外，不属于 JSON REST 集合。

## HTTP 方法语义

| 方法   | 语义                                  | 成功状态码                                                                          |
| ------ | ------------------------------------- | ----------------------------------------------------------------------------------- |
| GET    | 读取                                  | 200                                                                                 |
| POST   | 创建或动作                            | 创建资源时为 201；动作端点（login、refresh、logout、change-password、rotate）为 200 |
| PATCH  | 部分更新；省略的字段保持当前值        | 200                                                                                 |
| PUT    | 命名单例的 upsert（admin 运行时设置） | 200                                                                                 |
| DELETE | 删除或吊销                            | 默认 204 No Content（空 body）                                                      |

资源的更新动词用 PATCH 而非 PUT。文章与投递渠道的删除（`DELETE /posts/:id`、`DELETE /admin/posts/:id`、`DELETE /delivery/channels/:id`）返回 204，但响应体是 JSON 结果的端点返回 200：会话吊销（`DELETE /auth/sessions`、`DELETE /auth/sessions/:token_id`、`DELETE /admin/users/:id/sessions`、`DELETE /admin/sessions/:token_id`）返回 `{ "revoked": true }`，报告受影响行数的 admin 删除（`DELETE /admin/users/:id`、`DELETE /admin/delivery/channels/:id`）返回 `{ "deleted": <count> }`。

## 错误响应

| 场景                                                                   | 状态码 | ErrCode             |
| ---------------------------------------------------------------------- | ------ | ------------------- |
| 请求格式错误（JSON 反序列化失败、空 body、类型不匹配）                 | 400    | `ErrInvalidRequest` |
| 字段校验失败（required、长度、格式、自定义规则）                       | 422    | `ErrValidation`     |
| service 层识别的业务规则违规（密码策略、标题或正文大小、关键词表达式） | 422    | 所属域自己的错误码  |

400 与 422 的区分是语义性的：400 表示请求无法解析；422 表示请求能解析，但字段或业务规则拒绝了它。响应体结构、错误码组织与校验管线由 [errors.zh.md](errors.zh.md) 负责。`code` 是机器可读的；`message` 是人类可读且经过本地化的。

## 列表响应

分页列表端点返回扁平包裹结构 `{ items, total, page, limit, total_pages }`（admin 审计日志列表额外带 `facets` 字段）。`page` 默认为 1，`limit` 默认为 20、上限 100（超过上限返回 400），offset 为 `(page - 1) * limit`。条目数组一律命名为 `items`，让客户端类型在不同资源间保持统一。非分页集合只返回 `{ items }`——`GET /delivery/channels` 没有 `total`——会话列表则返回 `{ sessions }`。

## 认证模型

| 路由类别                                                                                | 认证方式                    | 中间件            | 限流                                                                        |
| --------------------------------------------------------------------------------------- | --------------------------- | ----------------- | --------------------------------------------------------------------------- |
| 公共读（`GET /:id`）                                                                    | 无                          | —                 | L1，按 IP                                                                   |
| 公共写（`POST /:post_key`）                                                             | PostKey（URL 路径中的 key） | PostKey           | L2，按 user_id（10/min + 1000/day）                                         |
| 认证 API（`/api/v1/*` 受保护路由）                                                      | JWT Bearer                  | AuthWithBlacklist | 写操作走 L3，按 user_id（30/min）；读操作不限流                             |
| 公共 API（`/oauth/*`、`/auth/login`、`/auth/refresh`、`/health`、`/ready`、`/version`） | 无                          | —                 | 登录端点使用专用登录限流器（每 IP 5/min）；`/auth/refresh` 与健康探测不限流 |

两种认证方式都会把 `user_id` 写入 gin context，因此限流统一沿 user_id 维度。PostKey 中间件以 403 `user_disabled` 拒绝被禁用用户的 key。JWT 中间件在每次请求时重新读取用户行，并拒绝不存在或未激活的用户、被列入黑名单的令牌，以及 `tv` claim 与用户 `token_version` 不一致的令牌。认证流程见 [auth.zh.md](auth.zh.md)。

## 限流

限流层级、维度、响应头、CORS 暴露，以及 429 上的 `Retry-After` 响应头由 [rate-limiting.zh.md](rate-limiting.zh.md) 负责。
