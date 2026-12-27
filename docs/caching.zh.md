# 读路径缓存

[English](caching.md) | 中文

markpost 的读路径缓存与传输最小化：三层缓存（浏览器、CDN、源站渲染缓存）、ETag/304、singleflight 加 ristretto、CDN 清除契约、删除驱动失效，以及压缩。Cloudflare 的运维细节见 [cloudflare.zh.md](cloudflare.zh.md)；渲染见 [markdown-rendering.zh.md](markdown-rendering.zh.md)；限流见 [rate-limiting.zh.md](rate-limiting.zh.md)。决策理由见[读路径性能优化 RFC（决策记录）](../.agents/rfcs/implemented/architecture/2026-07-09-read-path-performance-pass.zh.md)与[缓存清除可观测性 RFC](../.agents/rfcs/implemented/feature/2026-09-03-cache-purge-observability.zh.md)。

## 范围与负载

markpost 存储并分发 Markdown 内容 —— 一条通知、一次临时分享、一段粘贴 —— 不是社交文章。四个事实决定设计：

- **文章一次写入且不可变。** 没有编辑路径，因此失效收拢为删除，文章正文可以做激进的边缘缓存。
- **文章短寿命。** 保留期下限是 7 天。
- **读路径是热路径。** 写是低频创作（平均约 0.12 次/秒，硬上限为每用户每分钟 10 篇、每天 1000 篇）。
- **两种部署语境。** 项目既自托管交付，也作为官方 SaaS 实例运行；应用代码或配置默认值中没有固化任何 SaaS 专属取值。

## 硬件包络（SaaS 参考实例）

| 资源   | 限制   | 说明                                                                |
| ------ | ------ | ------------------------------------------------------------------- |
| CPU    | 2 核   | 由 markpost 容器内的 Caddy、Go 与 Next.js 共享；Postgres 是同级容器 |
| 内存   | 2 GB   | 所有进程共享                                                        |
| 磁盘   | 40 GB  | Postgres 数据、WAL 与容器层                                         |
| 带宽   | 3 Mbps | 出站峰值 **375 KB/s**                                               |
| 月流量 | 1 TB   | 375 KB/s 持续约 30.86 天 ≈ 1 TB                                     |

**链路即配额。** 把 3 Mbps 链路打满一个月就耗尽全部 1 TB 配额；省下的每个字节同时是链路余量与配额余量，因此传输最小化压倒 CPU 优化。3 Mbps 的源站每秒服务约 25 个压缩页面（375 KB/s ÷ 约 10 KB），因此 CDN 是 SaaS 实例的前置条件，而非增强项。管道更粗的自托管实例没有 CDN 也能运行；全部缓存逻辑都在源站。

## 三层缓存

| 层           | TTL                               | 失效方式                           |
| ------------ | --------------------------------- | ---------------------------------- |
| 浏览器       | `max-age=300`                     | 仅到期；服务器无法清除             |
| CDN          | `s-maxage=3600`                   | 到期、同步回源再验证与缓存标签清除 |
| 源站渲染缓存 | 无界（键 = QID + buildID + 变体） | 进程重启；删除或清理；发布轮换     |

**只有文章正文不可变 —— HTML 响应不是。** 响应把正文与可变外壳（样式表 `<link>`、页脚品牌、页面骨架）捆绑在一起，外壳随 CSS 或模板升级而变化。因此三个 TTL 不同，`immutable` 与一年期 CDN TTL 都不适用于 HTML。

- **浏览器**无法被服务器清除，因此给它 300 秒；下一次再验证会拿到新外壳。
- **CDN** 对源站再验证，因此持有页面一小时；外壳变化时源站返回带新 ETag 与新正文的 `200`。一年期 TTL 会把陈旧外壳冻结到手动清除为止，而一小时能让渲染器或 CSS 升级在一小时内传播，无需全站清除。
- **源站渲染缓存**以 QID 加发布维度为键；发布轮换会轮换命名空间，新二进制也会重启进程并清空内存。

## ETag 设计：对渲染后的响应做哈希

`ETag` 为客户端实际收到的内容取指纹。对输入（`body + title + cssHash + templateVersion`）做哈希行不通：goldmark 或 bluemonday 升级会改变渲染出的 HTML 却不改变输入，让 CDN 再验证不断续期陈旧外壳。对输出做哈希让这类问题不可能发生：渲染器、模板或 CSS 的任何变化都会自动改变 ETag。

- Markdown HTML：最小化渲染 HTML 的 `xxhash64`，即实际服务的字节。
- 原始 Markdown：`"# " + title + "\n\n" + body` 的 `xxhash64`。
- 邮件 HTML：JSON 编码后的 `RenderedEmail` 的 `xxhash64`，覆盖页面展示的每个字段。
- 原始邮件：原始 RFC 5322 消息字节的 `xxhash64`。

`xxhash64`（`github.com/cespare/xxhash/v2`）取代 SHA-256：ETag 生成不需要密码学抗碰撞性，xxhash 快约 20 倍，且经 ristretto 传递到达。64 位值以十六进制编码为 16 个字符；碰撞概率（2⁻⁶⁴）可忽略。它在 `singleflight.Do` 内每次未命中只计算一次，因此只有 leader 支付哈希成本。

## 渲染缓存键与值

键是 `qid + ":" + buildID + ":html"` 或 `qid + ":" + buildID + ":raw"`。值存储标题、正文、ETag、`createdAt`、文章类型，以及邮件文章的邮件页面数据；`createdAt` 让 handler 无需 DB 往返即可发出 `Last-Modified`。渲染器、模板与资源在进程内是常量，因此仅 QID 就决定输出；发布重启进程并清空缓存。`buildID`（`internal/web/buildid.go`，编译期注入的短哈希）防御未来不重启的模板热更新，变体后缀把 HTML 与 raw 分开。

## 未命中背后的渲染管线

管线（goldmark、原生 HTML 中和、bluemonday 净化、图片 referrer 策略）在 [markdown-rendering.zh.md](markdown-rendering.zh.md) 中规定。与缓存相关的步骤：singleflight leader 按 QID 读取文章（唯一索引上亚毫秒），用共享的并发安全 goldmark 实例渲染，用共享 bluemonday 策略净化，加上图片 referrer 策略并最小化；最小化输出被缓存并用于计算 ETag。邮件文章在渲染时用当前构建的净化器解析存储的消息，得到的 `RenderedEmail` 被缓存。DB 读取之后的步骤是正文的纯函数，在重启前逐字节一致。`?format=raw` 变体跳过 goldmark 与 bluemonday。leader 用 `context.WithoutCancel` 取数据，保留 trace 值但脱离首个调用方的取消，使一次断连不会让所有 singleflight 等待者一起失败。

## `singleflight` + ristretto 组合

快路径是 ristretto `Get`；未命中时请求进入 `singleflight.Do`，后者在内部再查一次缓存，避免与并发填充竞态。

| 层                         | 防御对象              | 机制             |
| -------------------------- | --------------------- | ---------------- |
| ristretto `Get`（`Do` 外） | 跨时间的重复请求      | map 查找，纳秒级 |
| `singleflight.Do`          | 瞬间内的并发          | `WaitGroup` 屏障 |
| ristretto `Get`（`Do` 内） | leader 执行期间的竞态 | 双重检查填充     |

**ristretto**（`internal/service/post/cache.go`）采用 TinyLFU 准入控制：读访问呈 Zipf 分布，普通 LRU 的热集会在一波一次性冷访问（如爬虫扫站）中流失；TinyLFU 仅在新条目比将被淘汰者更热时准入。`MaxCost` 以字节计（默认 128 MiB，经 `[render] cache_size_bytes`；条目成本为正文长度），写入异步批量提交，`NumCounters` 默认 100000（约为预期键数的 10 倍），`BufferItems` 默认 64。`[render] enabled` 可禁用缓存，小实例可缩小容量；构造失败会记日志并退化为空操作缓存，而不是中止启动。`markpost.render_cache.hit_total` 与 `miss_total` 在请求决策点计数，而非缓存内部，因此 singleflight 的复检不会虚增未命中；两个变体共享计数器。

## HTTP 缓存头

| 头                             | 取值                                  | 缘由                                                             |
| ------------------------------ | ------------------------------------- | ---------------------------------------------------------------- |
| `ETag`                         | 加引号的 16 位十六进制 xxhash         | 所服务表示形式的输出指纹                                         |
| `Last-Modified`                | `Post.CreatedAt` 的 HTTP 日期         | 文章一次写入，因此它就是真实最后修改时间；次级验证器             |
| `Cache-Control`（HTML 与 raw） | `public, max-age=300, s-maxage=3600`  | 浏览器 5 分钟新鲜度，共享缓存 1 小时新鲜度                       |
| `Cache-Tag`                    | `post-<qid>`                          | 一个代理键覆盖两个变体；Cloudflare 对访客剥离该头                |
| `Vary`                         | `Accept-Encoding`                     | 让 gzip 与 zstd 缓存条目各占独立位置                             |
| 文章 404                       | `public, max-age=60, s-maxage=60`     | 在边缘吸收 QID 枚举探测；其他错误保持不可缓存                    |
| 带指纹的静态资源               | `public, max-age=31536000, immutable` | URL 随内容变化而变化                                             |
| `/api/v1` 组                   | `Cache-Control: no-store`             | 动态载荷（含一次性 OAuth state）绝不能被共享缓存；handler 可覆盖 |

- **`public`** 允许共享缓存；**`max-age`** 是浏览器寿命；**`s-maxage`** 仅对共享缓存覆盖它。
- **不使用 `stale-while-revalidate`。** `s-maxage` 蕴含 `proxy-revalidate`，共享缓存不得提供陈旧内容；Cloudflare 同步再验证（`EXPIRED`）。让 SWR 生效需要放弃 `s-maxage`，改用免费版下限为 2 小时的 Edge Cache TTL，与一小时升级传播目标冲突。
- **`immutable` 只出现在带指纹的静态资源上**，绝不出现在 HTML 或 raw 上：它们的 URL 不随发布变化，且文章可被删除，标 `immutable` 会让浏览器永远不知道删除。
- **`If-None-Match` 优先于 `If-Modified-Since`**，因此陈旧的 `Last-Modified` 不会导致错误的 `304`；匹配采用强比较，接受列表、`*` 与前导 `W/`，且从不发出弱验证器。

### 谁处理 304

| 情形                           | 处理者                                                                          |
| ------------------------------ | ------------------------------------------------------------------------------- |
| CDN 边缘命中，浏览器再验证     | **Cloudflare** 用其存储的 ETag 回答 `304`；源站永远看不到请求                   |
| CDN 副本超过 TTL，向源站再验证 | **Gin handler** 将 `If-None-Match` 与渲染缓存 ETag 比较；匹配则返回无正文的 304 |
| 无 CDN                         | **Gin handler**，同一路径                                                       |

命中时 handler 完全跳过 goldmark 与 bluemonday；未命中时渲染并填充缓存。Caddy 既不生成也不比较 ETag，`304` 响应无正文且不被压缩。

## CDN 缓存与清除契约

Cloudflare 免费版提供无限带宽、为 3 Mbps 背后的 2 核源站提供不计量的 DDoS 防护，以及全球 anycast 边缘；每天 10 万次的免费额度针对 Workers，而 markpost 不使用 Workers。锁定风险近乎为零：Cloudflare 是可通过 DNS 指向的反向代理，应用不内嵌任何专有 API，`[cloudflare]` 段是可选的。接入、SSL 模式与 IP 接力见 [cloudflare.zh.md](cloudflare.zh.md)。

**清除 API。** 所有套餐都提供全部清除方法；免费版限制为按账号的令牌桶：每分钟 5 次清除请求、容量 25、每次请求 100 个操作（标签或 URL），全球文档化延迟低于 150 ms。删除使用按缓存标签清除：一次 `POST /zones/{zone}/purge_cache`，正文为 `{"tags":["post-<qid>"]}`。即便假设每天 3 000 次删除（约每分钟 2 次），也远低于上限。拒绝“清除一切”，因为它会让所有缓存文章同时回源 —— 一场惊群；缓存标签不可用时存在按 URL 清除的回退。

**尽力而为且异步。** 删除 handler 同步移除源站渲染缓存条目，再经 `Purger` 接口（`internal/service/post/purger.go`）在后台 goroutine 入队清除：配置了 `api_token` 与 `zone_id` 时用 `cloudflarePurger`，否则用 `noopPurger`。QID 在进入 JSON 正文前被净化，失败只记日志并吞掉、不重试，清除运行在脱离请求的 15 秒上下文上。删除在源站立即生效、在 CDN 近乎立即生效（低于 150 ms）、在浏览器最多陈旧 5 分钟。

**指标。** 源站导出 `markpost.render_cache.hit_total`/`miss_total` 与 `markpost.cdn.purge_success_total`/`failure_total`/`skipped_total`；Cloudflare 在 `CF-Cache-Status` 中报告边缘视角。健康状态是“小源站请求量上的高源站命中率”，因为边缘 `HIT` 从不回源；`MISS`/`EXPIRED` 表示某个 POP 回源了，再由源站命中/未命中划分决定是否发生渲染；`DYNAMIC`/`BYPASS` 标记边缘不缓存的流量（`no-store` 的 API 组、已认证页面）。没有 Cloudflare 的自托管实例上，只有 `purge_skipped_total` 持续上升是预期现象；清除成功后该文章下一次抓取在边缘出现 `MISS`/`EXPIRED`，则说明删除已传播。

## 删除与失效

删除端点是 `DELETE /api/v1/posts/:id`（JWT 所有者）与 `DELETE /api/v1/admin/posts/:id`（管理员）。`DeletePostByQID(ctx, qid, ownerID)` 删除 DB 行（`ownerID > 0` 时按所有者限定，管理员路径不限定；没有行匹配时返回 `ErrNotFound`），同步移除两个渲染缓存条目，并入队清除。ristretto 包装的 `Delete` 调用 `cache.Wait()`，因此并发渲染留下的待处理缓冲 `Set` 无法在删除后重新准入该条目。

`PruneExpired` 删除 DB 行与源站缓存条目（仓储返回被清理的 QID），但不做 CDN 清除：已过期临时内容的陈旧但无害投递是可接受的取舍，且清理量可能很大；CDN 边缘副本最多滞留到其一小时 TTL。

## 发布窗口分析

发布重启进程并清空内存缓存，因此此后每个 CDN 副本再验证的文章都会未命中并重新渲染。这不会形成尖峰：CDN 副本按各自的 TTL 计划惰性再验证，TTL 在副本上次填充或验证时设定而非发布时，因此再验证分布到发布后的一小时里，许多 POP 也会把单篇文章的各地副本错开。最坏算术 —— 1,000,000 篇缓存文章都在一小时内再验证 —— 约为 278 请求/秒 ≈ 双核的 42%；真实活跃缓存规模远小于此，所以 42% 是上限而非预期。真正的惊群情形（一篇极热文章同时被许多 POP 再验证）由 `singleflight` 化解：同一 QID 的五十次并发再验证收敛为一次渲染。低流量窗口部署仍是免费的额外余量。

## 自托管兼容性

| 层级             | 组件                                                                                                                                                                                  | 自托管行为                                                             |
| ---------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------- |
| 镜像内，始终开启 | Caddy `encode`、CSS 与 JS 外置加最小化加 `go:embed`、HTML 最小化、带 ETag/304 的 HTTP 缓存头、Postgres 连接池/lz4/GUC 调优、singleflight 加 ristretto、限流器、删除端点加源站缓存失效 | 纯代码；随镜像交付，零配置                                             |
| 外部，可选       | Cloudflare CDN、B2/WAL 备份                                                                                                                                                           | 挂在镜像前或后的运维层；可使用、忽略或替换为等价物；应用代码不引用它们 |

CDN 是推荐项而非必需项；管道更粗的自托管实例没有它也能运行。渲染缓存有 `[render] enabled` 开关与可调容量，`config.go` 或 `config.example.toml` 中没有 SaaS 专属值，部署模式只在 Caddyfile、DNS 与可选的 `[cloudflare]` 段上不同；Go 二进制完全相同。拓扑见 [cloudflare.zh.md](cloudflare.zh.md)；备份见 [backup.zh.md](backup.zh.md)。

## 压缩与页面权重

在 3 Mbps / 1 TB 预算下，字节削减压倒 CPU 优化。正文受 `[post] body_max_bytes` 封顶（生产模板为 262144，默认 32768）；实测压缩性见 `scripts/loadtest/CAPACITY_REPORT.md`。

### HTTP 压缩

`encode zstd gzip` 位于 `docker/caddy/core` 的 `markpost_site` 片段，每个环境的 Caddyfile 都导入它；Caddy 按 `Accept-Encoding` 逐请求选择。

- **zstd** 以约 3 倍速度达到或超过 gzip 的压缩比，并在同等 CPU 成本下对文本与 HTML 通常产出小 5–10% 的输出。
- **gzip** 是面向不声明 zstd 的客户端的通用回退。
- **brotli** 与**服务端预压缩**被拒绝：brotli 需要非默认 Caddy 构建且收益边际，预压缩只帮助静态资源 —— 带指纹的资源本就很小且已用不可变缓存 —— 而动态 HTML 与 raw 响应无法预压缩。

`Vary: Accept-Encoding`（压缩时由 Caddy 设置，其余情况由 handler 显式设置）让 gzip 与 zstd 变体各占独立缓存条目；`304` 响应无正文且不被压缩。Caddy 压缩时把协商出的编码追加到强 ETag（`"<hash>-gzip"` 或 `"<hash>-zstd"`）；源站发出裸哈希，低于 Caddy 压缩阈值的响应保持裸形式，`If-None-Match` 无论携带哪种形式都能再验证得到 `304`（`304` 本身携带裸形式）。

### CSS 与 JS 外置、最小化与指纹

三个页面资源提前构建并嵌入：`backend/templates/post.css` 变为 `/static/post.<hash>.css`，`backend/templates/email.js`（调整邮件 iframe 高度并在查看者时区显示时间）变为 `/static/email.<hash>.js`，`backend/templates/markpost.svg`（标志，页面的品牌图与 favicon）变为 `/static/markpost.<hash>.svg`。由 `go generate ./internal/web` 运行的 `backend/cmd/buildcss` 用 `github.com/tdewolff/minify/v2`（纯 Go，无 Node 工具链）最小化 CSS 与 JavaScript，SVG 原样保留，对字节（含末尾换行）计算 `xxhash64`，把带指纹的文件写到 `backend/internal/web/`，生成暴露 `CSSHash`、`JSHash` 与 `IconHash` 及 `go:embed` 字节访问器的 `csshash.go`、`jshash.go` 与 `iconhash.go`，并删除旧的带哈希文件。

模板引用 `/static/post.{{.CSSHash}}.css`、`/static/email.{{.JSHash}}.js` 与 `/static/markpost.{{.IconHash}}.svg`。内容变化会得到不同哈希，产生新文件名与 URL；每个浏览器都取回新资源，`Cache-Control: public, max-age=31536000, immutable` 严格正确，因为 URL 随内容变化。HTML 的一小时 CDN TTL 自然轮换到新外壳，因为 href 变化改变了渲染出的 HTML，由输出哈希 ETag 自动捕捉；静态资源无需清除 API，因为 URL 就是版本。

`StaticAsset` handler（`internal/api/rest/v1/static.go`）在 `GET /static/:filename` 以不可变缓存头服务嵌入字节，其他文件名返回 404。运行期无文件系统依赖，因此在每个部署语境中行为一致。

### 渲染期 HTML 最小化

渲染出的 Markdown HTML 在渲染管线（`internal/service/post/post.go`）内用 `tdewolff/minify` 的 HTML 最小化器最小化：最小化器在 `NewService` 中与 goldmark 实例、bluemonday 策略一起构建一次，跨 goroutine 复用。存入渲染缓存并用于计算 ETag 的是最小化后的 HTML，因此 ETag 与服务的字节永远一致。最小化从外壳剥除空白、注释与冗余标签；已经净化过的正文可以安全最小化。
