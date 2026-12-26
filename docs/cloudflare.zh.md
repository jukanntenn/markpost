# Cloudflare CDN

[English](cloudflare.md) | 中文

markpost 既作为可自托管软件发布，也作为官方 SaaS 实例运行；应用代码与配置默认值中没有任何 SaaS 专属内容，各种模式下的 Go 二进制和配置结构完全一致。本页规定三种部署模式、Cloudflare 接入、源站保护、缓存规则与清除契约，以及各模式下 Caddyfile 的差异。缓存设计见 [caching.zh.md](caching.zh.md)；运维步骤见 [deployment-cloudflare.zh.md](deployment-cloudflare.zh.md)；各环境见 [deployment.zh.md](deployment.zh.md)。

## 部署模式

三种模式只在部署拓扑、Caddyfile 与 DNS 上不同。

| 模式                 | 源站      | DNS                       | TLS 终止                                                                          | CDN | Caddyfile                                                                       | 典型用途             |
| -------------------- | --------- | ------------------------- | --------------------------------------------------------------------------------- | --- | ------------------------------------------------------------------------------- | -------------------- |
| **SaaS**             | VPS       | 域名 → Cloudflare（代理） | Cloudflare 边缘（访客侧）+ 宿主机 Caddy 网关上的 Origin CA（源站侧，Full strict） | 是  | 宿主机网关 `markpost.caddy.j2` + `Caddyfile.production.j2`（明文 HTTP，仅回环） | 官方实例             |
| **自托管（带域名）** | VPS / NAS | 域名 → 源站 IP（仅 DNS）  | Caddy 自动 Let's Encrypt + HTTPS 重定向                                           | 否  | 导入内置 core 的按域名包装                                                      | 个人 / 小团队自托管  |
| **Homelab**          | NAS       | 无（局域网 IP:port）      | 无（明文 HTTP）                                                                   | 否  | `docker/Caddyfile`（`:2053`，无 TLS）                                           | 家庭网络、可信局域网 |

**CDN 只是 SaaS 参考实例的前提条件。** 3 Mbps 的源站无法直接承担每秒数百次读取；带宽更宽的自托管实例可以不用 CDN。没有 CDN 也不会出问题：所有缓存逻辑都在源站，CDN 只增加一层边缘缓存。

## SaaS 接入

```
Visitor ──HTTPS:443──> Cloudflare edge (proxied, Full strict) ──HTTPS:443──> host Caddy gateway (Origin CA) ──HTTP──> 127.0.0.1:8080 → container Caddy :2053 ──> Go :7330 / static export
```

边缘监听 443，并以 443 连接源站，由宿主机共享的 systemd Caddy 网关（`import /etc/caddy/conf.d/*.caddy`）终止 TLS，再把该域名反向代理到容器仅回环发布的端口。容器的 Caddy 提供 Next.js 静态导出文件，并把 API 路径反向代理给 Go 二进制；没有 Node 服务器。SaaS 模式下两个 Caddy 都不运行自动 Let's Encrypt：代理域名解析到 Cloudflare IP，ACME HTTP-01 校验永远到不了 VPS。

### DNS 与橙云

1. 把域名添加到 Cloudflare（Free 套餐）。
2. 创建一条内容为 **VPS 真实 IP** 的 **A 记录**。
3. 把该记录设为**代理（橙色云朵）**。
4. 把注册商处的 nameserver 指向 Cloudflare 分配的 NS 对。

开启橙云后，公网 DNS 查询返回的是 Cloudflare 的任播 IP，而不是 VPS IP；A 记录里的 VPS IP 只有 Cloudflare 回源时才会看到，而仅 DNS 则会直接返回服务器真实地址。只有 A/AAAA/CNAME 记录可以代理；MX 与 TXT 始终是仅 DNS。代理记录的 TTL 固定为 Auto（300 秒，不可修改）。

### TLS：Full (strict) 与源站端口

Cloudflare 把 TLS 分成两个独立段：访客到边缘，由边缘上的 Cloudflare 托管证书终止；边缘到源站，由控制台中的 SSL/TLS 模式决定。markpost 选择 **Full (strict)**：源站证书必须有效、来自公开信任的 CA 或 Cloudflare Origin CA，且与主机名匹配。官方明确不建议带登录功能的应用使用 Flexible，而 markpost 有登录、管理写入路径和修改密码功能。

**端口。** 访客通过 443 访问边缘，源站侧也必须落在 443：在 Cloudflare 的代理 HTTPS 端口中，除 443 外全部禁用缓存，且重新启用属于 Enterprise 专属功能。由于 443 只能绑定一个进程，它由 VPS 共享的宿主机 Caddy 持有，各服务以 `conf.d` 站点块形式加入；markpost 容器只把明文 HTTP 端口发布到回环地址（`127.0.0.1:8080` → 容器 `:2053`）。

### Origin CA 证书

Cloudflare Origin CA 证书免费、有效期 15 年、只被 Cloudflare 信任，对橙云背后的自托管源站没有续期负担。在 **SSL/TLS → Origin Server → Create Certificate** 中创建，选择 RSA（2048）、覆盖该域名的主机名和 15 年有效期；下载证书与私钥（私钥只显示一次）并保存到 VPS（`/app/certs/origin.pem`、`/app/certs/origin.key`）。宿主机网关用这张证书处理源站侧 TLS：一个 `tls` 指令指向这两个文件的域名站点块，由 `devops/ansible/templates/markpost.caddy.j2` 部署到 `/etc/caddy/conf.d/markpost.caddy`。容器 Caddy 在裸端口上以明文 HTTP 监听（`devops/ansible/templates/Caddyfile.production.j2`）。

### 源站保护

橙云本身并不能阻止知道 VPS IP 的人直接连接源站。以下两层防护作用在 **VPS 宿主机防火墙**上，而不是 Caddy 上：

1. **只放行 Cloudflare CIDR，其余全部丢弃**（基线做法）。权威列表见 `https://www.cloudflare.com/ips/`。
2. **Authenticated Origin Pulls**（可选加固）：由 Cloudflare 出示客户端证书的 mTLS，非 Cloudflare 的请求得不到响应。它要求 Full 或 Full (strict)。

CIDR 白名单是包级别的强制手段；Caddy 的 `trusted_proxies` 处理的是转发头，不是数据包。`devops/ansible/group_vars/production/vars.yml` 中的 `cloudflare_cidrs` 变量是这份列表的文档化归属——没有模板消费它——Cloudflare 偶尔会更新其网段，因此运维需要重新同步防火墙。

### 客户端 IP 传递

橙云背后，源站看到的直接对端只有 Cloudflare IP。`CF-Connecting-IP` 携带真实客户端 IP，Cloudflare 会在边缘覆盖访客伪造的同名头，容器的 `backend_xff` Caddy 片段再用它重写 `X-Forwarded-For`，使应用只收到单一取值；gin 只信任回环对端。这一传递机制、其信任锚点以及为何不使用 `gin.PlatformCloudflare`，见 [rate-limiting.zh.md](rate-limiting.zh.md)。

## 缓存

### 缓存什么

Cloudflare 按文件扩展名而非 MIME 类型决定是否缓存，默认不缓存 HTML 与 JSON；仅靠源站响应头无法扩大可缓存范围。要让文章页可缓存，需要一条 **Cache Rule**：`URI Path` `starts with` `/p-` → **Eligible for cache**，并把规则的 Edge TTL 留空。一旦具备资格，TTL 来自源站：`RenderPost` 返回的 HTML 带 `Cache-Control: public, max-age=300, s-maxage=3600`。Cloudflare 会遵循源站缓存头（Origin Cache Control，默认开启，Free、Pro、Business 套餐无法关闭），因此这些指令真实生效。

### 为什么写入与鉴权流量可以安全走 CDN

把所有流量（含写入与鉴权请求）都放在橙云后面是安全的，因为 Cloudflare 不缓存以下响应：

- **非 GET 方法**从不缓存，所以所有写入——创建、删除、修改密码、推送写入——都会回源。
- **带 `Authorization` 的响应**在 Origin Cache Control 下不缓存，除非同时带有 `must-revalidate`、`public` 或 `s-maxage`；markpost 的鉴权路由都不带这些指令。
- **带 `Set-Cookie` 的响应**不缓存，因此登录、OAuth 与刷新响应都会回源。

唯一有意在边缘缓存的路径是公开读取 `GET /:qid`。

<a id="cf-cache-status-reference"></a>

### CF-Cache-Status

响应头 `CF-Cache-Status` 用于诊断缓存行为：

- `HIT` / `MISS` / `EXPIRED` —— 由边缘缓存返回 / 未命中，从源站获取 / 曾缓存但 TTL 已过，同步重新校验。
- `REVALIDATED` / `UPDATING` / `STALE` —— 源站经 304 确认未变化 / 已过期，后台重新校验期间返回旧内容 / 已过期且源站不可达，返回旧内容。
- `DYNAMIC` / `BYPASS` —— 不具备缓存资格 / 源站指示绕过（`no-cache`、`private`、`max-age=0` 或 `Set-Cookie`）。
- `NONE` 或 `UNKNOWN` —— Cloudflare 在到达缓存前就已响应（Worker、WAF 拦截、重定向）。

如果文章页持续显示 `DYNAMIC`，说明 Cache Rule 缺失或未匹配 `/p-*`；重复请求时先 `MISS` 后 `HIT` 即可确认缓存生效。

## 缓存清除

### 清除 API 契约

markpost 在删除文章时发起一次尽力而为的**缓存标签清除**：

- **端点：** `POST https://api.cloudflare.com/client/v4/zones/{zone_id}/purge_cache`。
- **鉴权：** `Authorization: Bearer <api_token>`，使用按区域限定的 API Token，需要 **Zone → Cache Purge** 权限——而不是账号级的 Global API Key。
- **请求体：** `{"tags":["post-<qid>"]}`。
- **尽力而为、不重试：** 请求丢失或被限流时，依靠 `s-maxage=3600` 自然过期兜底。

`backend/internal/service/post/purger.go` 用原生 `net/http` 调用精确实现了这一契约，不引入 SDK 依赖；未配置 API Token 或 Zone ID 时返回一个只记录跳过计数的空操作 purger。Free 套餐允许每分钟 5 次清除请求（令牌桶容量 25），远高于每次删除一个标签的用量。清除只由用户或管理员的主动删除（`DeletePostByQID`）触发；后台清理 `PruneExpired` 刻意不发起清除——见 [caching.zh.md](caching.zh.md)。

### Cache-Tags

Cache-Tags 是 Cloudflare 的替代键（surrogate key）。`RenderPost` 在 HTML 与原始内容两种响应上都设置 `Cache-Tag: post-<qid>`；Cloudflare 把标签关联到缓存对象，并在返回给访客前剥离该响应头，按标签清除会让所有携带该标签的对象强制 MISS，无论边缘保存了多少种 `Accept-Encoding` 变体。没有这个响应头，按标签清除匹配不到任何对象。

## 各模式的 Caddyfile 选择

- **Homelab** —— 镜像默认的 `docker/Caddyfile`：全局 `auto_https off`，在 `:2053` 上提供明文 HTTP，从内置 core `docker/caddy/core` 导入 `markpost_site backend markpost_static`，不设 `trusted_proxies`。没有反向代理链，`ClientIP()` 直接可用。
- **自托管（带域名）** —— 一个导入内置 core 的按域名包装增加域名站点块，从而启用 Caddy 的自动 HTTPS（Let's Encrypt）与 HTTP→HTTPS 重定向。由于 Caddy 只服务该主机名，直接访问 `IP:port` 不会匹配、也不会被路由；compose 应暴露 80 与 443 以便 ACME 使用。此时没有 `[cloudflare]` 配置，purger 为空操作。
- **SaaS** —— 两个 Caddy。宿主机网关用 Origin CA 证书绑定 443（`markpost.caddy.j2`）并代理到 `127.0.0.1:8080`。容器包装（`Caddyfile.production.j2`：`auto_https off`、`import core`、`import markpost_site backend_xff markpost_static_cdn`）在 `:2053` 上提供明文 HTTP，仅回环发布：`backend_xff` 加上 `trusted_proxies private_ranges` 以及从 `CF-Connecting-IP` 重写 `X-Forwarded-For`，`markpost_static_cdn` 给 `/_next/static/*` 加上 immutable 的 `Cache-Control`，并给静态 HTML 页加 5 分钟 `max-age`。
