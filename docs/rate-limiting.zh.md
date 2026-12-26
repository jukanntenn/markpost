# 限流

[English](rate-limiting.md) | 中文

面向公开读路径、认证写路径与登录端点的请求限流：构建于 tollbooth v8 之上的四个独立令牌桶限流器，各限定一个路由类别，并以真正标识行为者的维度为键。接线位于 `cmd/server/main.go`（`SetupRoutes`）与 `internal/middleware/rate_limit.go`；配置位于 `[ratelimit]`。决策理由见[读路径性能优化 RFC（决策记录）](../.agents/rfcs/implemented/architecture/2026-07-09-read-path-performance-pass.zh.md)。

## 四个限流器

| 限流器                 | 路由                                                                                                                                                | 键        | 速率（默认）                                                                   |
| ---------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- | --------- | ------------------------------------------------------------------------------ |
| **read**（L1）         | `GET /:id`（公开文章渲染）                                                                                                                          | 客户端 IP | 100/秒，突发 200                                                               |
| **public_write**（L2） | `POST /:post_key`                                                                                                                                   | `user_id` | 10/分（0.1667/秒），突发 20；**外加**每日上限 1000/天（0.01157/秒，突发 1000） |
| **authed_write**（L3） | JWT 组写路由（`POST /auth/logout`、`POST /auth/change-password`、`POST /post-key/rotate`、投递渠道写入、`DELETE /posts/:id`、会话吊销、管理员写入） | `user_id` | 30/分（0.5/秒），突发 60                                                       |
| **login**              | `POST /auth/login`、`POST /oauth/login`                                                                                                             | 客户端 IP | 5/分（0.0833/秒），突发 5                                                      |

- **L1** 宽松，因为 CDN 吸收绝大多数读取；它只治理对源站再验证的那一小部分，而 IP 是公开读路径上唯一可用的标识。
- **L2** 以 `user_id` 为键，由在限流器之前运行的 `PostKey` 中间件解析；轮换 post key 无法逃避限额，且维度与 L3 一致。10/分与 1000/天上限是业务硬限制。
- **L3** 以 JWT（`AuthWithBlacklist`）中的 `user_id` 为键。读（GET）留在限流器之外，因此列表不消耗写预算。
- **login** 是面向凭据端点的专用按 IP 限流器，这些端点没有可作键的已认证身份；5/分的紧默认值用于挫败撞库。

tollbooth 的令牌桶是固定 1 秒窗口，因此 L2 的每日上限是第二个限流器，速率 `1000/86400` 每秒、突发 1000 ——“每天 1000 个，可一次性突发花完”。在 UTC 午夜花光全部 1000 个令牌的用户每个额外令牌要等约 86 秒，对低频创作可以接受，且避免了按日期作键的计数器。

**429 响应**携带由桶补充时间计算的 `Retry-After`，以及经 `apierr.RespondError` 的自定义 i18n JSON 正文；tollbooth 自己的响应写入路径被绕过。中间件不设置 `RateLimit-*` 头；默认 CORS 暴露列表包含 `Retry-After`、`X-Rate-Limit-*` 集合，以及 `RateLimit-Limit`、`RateLimit-Reset` 与 `RateLimit-Remaining`，让浏览器客户端在它们出现时可读取（`config.go`）。

**匿名客户端。** 空的 `c.ClientIP()` 立即返回 `429`，而不是把所有匿名客户端折叠进共享的 `"unknown"` 桶，因此一个匿名攻击者无法耗尽所有人的限额。按用户作键的限流器上无法解析的 `user_id` 同样返回 `429`，因此限流器必须运行在设置它的认证中间件之后。选 `429` 而非 `400`，因为语义是“你正在被限流”，而不是“请求格式错误”。

**豁免。** `GET /api/v1/health`、`GET /api/v1/ready` 与 `GET /api/v1/version` 注册在每个限流器组之外；健康检查在回环定时器上访问 health、可用性监控轮询 ready，让它们受 L1 约束会在负载下造成假阳性健康失败。

## 客户端 IP 恢复

中间件调用 gin 的 `c.ClientIP()`（应用可信代理逻辑）并把结果传给 `tollbooth.LimitByKeys`；tollbooth 自己的 `SetIPLookup` 不做可信代理校验。在 SaaS 拓扑中全部流量走 Client → Cloudflare → 宿主 Caddy 网关 → 容器 Caddy → Go：Cloudflare 断言 `CF-Connecting-IP`，`backend_xff` Caddy 片段把 `X-Forwarded-For` 改写为该单值，gin 信任回环（`127.0.0.1`、`::1`），源站防火墙与仅回环端口发布锚定该头的真实性。不使用 `gin.PlatformCloudflare`，因为它不做 CIDR 检查。防火墙 CIDR 维护与完整接力见 [cloudflare.zh.md](cloudflare.zh.md)。

## 配置

默认值位于 `backend/config.example.toml` 的 `[ratelimit.read]`、`[ratelimit.public_write]`、`[ratelimit.authed_write]` 与 `[ratelimit.login]` 下，与上表一致；每个值都可由运维者调节，并经 `MARKPOST_RATELIMIT__*` 映射环境变量。`internal/middleware/rate_limit_fuzz_test.go` 对键构造做模糊测试，`rate_limit_test.go` 覆盖限流器隔离、匿名 429 路径与健康豁免。
