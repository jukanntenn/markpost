# 投递

[English](delivery.md) | 中文

当文章创建时，markpost 向作者每个启用且关键词过滤匹配的投递渠道发送一张飞书可交互卡片。投递是尽力而为且至少一次的，持久化在 PostgreSQL 中，并受 40 分钟墙约束。决策理由见[投递队列 RFC（决策记录）](../.agents/rfcs/implemented/architecture/2026-07-10-persistent-best-effort-delivery-queue.zh.md)；[keyword-filter.zh.md](keyword-filter.zh.md)；[email-posts.zh.md](email-posts.zh.md)；[metrics.zh.md](metrics.zh.md)；[observability.zh.md](observability.zh.md)。

## 产品语义

- **触发：** 仅文章创建（`CreatePost`）；没有更新或删除触发的投递，且文章不可变。
- **目标：** 飞书 webhook URL（`ChannelKindFeishu`）。
- **尽力而为，不保证送达。** 契约是“在有界窗口内尽力尝试”（40 分钟过期墙），而非“恰好一次投递”。重试序列耗尽后仍无法到达飞书的通知记为 `failed` 并展示给用户，不会被永远重试。
- **延迟可接受。** 数秒到数分钟的延迟没有问题，因此可以采用持久化加调度重试，而非同步发送。

## 状态与队列表

### `Status` 枚举

两张表共享 `Status`，它是映射到 `smallint` 的 Go `int8`。Pending 为 0，使数据库默认值落在 pending 上。没有原生 ENUM 列：新状态就是新常量，无需 schema 变更；数值映射永远只允许追加 —— 在序列中间插入状态会给后续状态重新编号并损坏行。

| 状态        | 取值 | 含义           | 触发时机                               |
| ----------- | ---- | -------------- | -------------------------------------- |
| `pending`   | 0    | 等待中或投递中 | 初始；在途                             |
| `delivered` | 1    | 一次发送成功   | 任一次尝试成功                         |
| `failed`    | 2    | 重试序列耗尽   | 序列耗尽或不可重试错误                 |
| `expired`   | 3    | 过期墙已过     | `pending` 且 `created_at + wall < now` |

### `delivery_attempts`（热队列）

一行仅在投递进行期间存在，最多 40 分钟。到达任一终态时，行在同一事务内归档进 `delivery_history` 并删除（`ArchiveAndDelete`），因此稳态行数以墙窗口为界（116 任务/秒上限下约 280,000 行 ≈ 22 MB）。

`user_id` 是唯一的反范式列：它虽可经 `post_id` 推导，但调度器与历史查询按用户过滤，避免热路径上的 join 是有意取舍。指向 `users`、`posts` 与 `delivery_channels` 的外键均使用 `ON DELETE CASCADE`；级联是安全的，因为一次尝试至多存活 40 分钟，删除父行只会触及一个小而有界的集合。不存储文章正文或标题快照：文章凭 7 天保留期比尝试活得久，因此 worker 在投递时做主键查询，尝试行保持窄小（约 80 字节）。

### `delivery_history`（冷归档）

`delivery_history` 是冷态的、面向用户的终态记录，按历史窗口保留。`user_id`、`post_id` 与 `channel_id` 可空且 `ON DELETE SET NULL`：一个用户的 7 天历史可包含数百万行，级联删除用户会在一个事务内爆发大量死元组；`SET NULL` 保留该行，UI 渲染本地化的已删除用户、已删除文章或已删除渠道占位符。

历史严格范式化：标题、渠道名与用户名在读取时 join，行本身记录 `status`、`last_error`、`error_category` 与 `created_at`。`error_category` 对失败行保存发送失败类别，对 delivered 与 expired 行为空。按每行约 60 字节、7 天约 7000 万行计，该表约 4.2 GB。

仓储层在该表上提供带用户、渠道、状态与错误类别过滤的分页历史，每渠道最新结果、每日统计、今日计数、周环比差值，以及锁定渠道查询（24 小时窗口内全部失败或失败率超过 50%）。

## 索引设计与表调优

认领查询是 `WHERE status = 0 AND next_at <= ? ORDER BY next_at`。GORM tag 无法表达部分索引或存储选项，因此由迁移声明。

- **`idx_da_pending`** 建于 `delivery_attempts (next_at) WHERE status = 0`，让索引保持极小并与 HOT 更新配合：状态迁移的 UPDATE 会改 `next_at`（预留推进），但同时离开部分谓词，因此该行离开索引而非原地重建。
- **`idx_dh_user_channel_created`** 建于 `delivery_history (user_id, channel_id, created_at DESC)`，以始终存在的用户等值条件开头，接可选的渠道等值条件，尾部 `created_at DESC` 服务有序分页。**`idx_dh_created`** 建于 `(created_at DESC)`，服务没有用户谓词、无法使用复合索引的管理员全量历史视图；**`idx_dh_error_category`** 支撑管理员的错误类别过滤。
- **存储选项：** `delivery_attempts` 使用 `fillfactor = 90` 以便同页 HOT 更新，并配合激进 autovacuum（`autovacuum_vacuum_scale_factor = 0.05`、`autovacuum_vacuum_threshold = 1000`、`autovacuum_analyze_scale_factor = 0.02`、`autovacuum_analyze_threshold = 1000`）；只追加的 `delivery_history` 使用 `fillfactor = 100` 以完整填页。

## 保留

`delivery_history` 的保留按行决定：用户的 `retention_days` 覆盖 `[delivery] history_retention`（默认 `168h`）；`0` 永久保留，NULL 继承全局窗口。因用户删除而成为孤儿的行（`user_id` 为 NULL）使用全局窗口，因此清扫对 `users` 做 LEFT JOIN。清扫用子查询 `LIMIT` 循环分批删除；服务器在 `[retention].schedule` 上每日运行（`internal/jobs/retention.go`），`prune-delivery-history` CLI（命令行界面）子命令按需运行同一过程。历史只追加，因此 DELETE 从不与更新争用。`delivery_attempts` 没有集中清扫：每个终态操作删除自己的行，把清理分散开且不会造成大量死元组爆发。

## 容量包络

硬件包络是 2 核 / 2 GB / 3 Mbps。最坏负载是 10,000 名用户每人每天 1000 篇打满 L2 写限额，即持续约 116 篇/秒。投递是 I/O 密集的：在 116 任务/秒下，子系统（过滤、DB 写入、HTTP 扇出）消耗不到双核的 7%，关键词过滤编译并匹配 256 字节标题约 1.6 µs。单个 goroutine 在 300 ms 响应下上限约 3 任务/秒，比上限低两个数量级；有界缓冲区会填满并丢弃投递。

## 三层

| 层     | 职责                                         | 机制                                            | 缘由                               |
| ------ | -------------------------------------------- | ----------------------------------------------- | ---------------------------------- |
| 持久化 | 在重启后存活；保住待处理工作                 | `delivery_attempts` 表                          | 持久化属于数据库，不属于 worker 池 |
| 调度   | 扫描到期任务；认领时避免重复投递；施加过期墙 | 1 秒 Go ticker 加 `FOR UPDATE SKIP LOCKED` 认领 | 简单轮询不需要外部消息代理         |
| 并发   | 发起有界并行的飞书 HTTP 调用                 | pond v2 worker 池                               | 限制出站速率与带宽                 |

连接池是 `github.com/alitto/pond/v2`，配置 `WithQueueSize(queue_size)` 与 `WithNonBlocking(true)`。队列满时 `pool.Go` 返回 `ErrQueueFull`；任务被丢弃并记一行日志，尝试保持已认领状态直至 `next_at` 预留到期，下一个 tick 再认领它。池还提供优雅排空（`StopAndWait`）与 panic 恢复。

## 入队路径

入队在 `CreatePost` 内、文章行存在后同步运行：加载作者的渠道，保留启用项，编译关键词过滤并与文章标题匹配，然后为每个匹配渠道插入一条 pending 尝试，`next_at = now`、`attempts = 0`。过滤在持久化之前运行，因此只有匹配渠道产生行；表达式编译失败的渠道被跳过并记日志。`Dispatcher.Enqueue` 是尽力而为的，绝不返回错误：任何失败（渠道列表、编译、批量插入）都被记录并吞掉，使投递永远不会让文章创建失败。成功会按插入行数增加 `markpost.delivery.pending`。

## 调度器与认领

一个 goroutine 每 `[delivery] scan_interval`（默认 1 秒）滴答一次，依次执行过期墙清扫与认领。两者均按 64 行分批，并使用子查询 `LIMIT` 形式（`WHERE id IN (SELECT ... LIMIT N)`），因为 PostgreSQL 不允许在 UPDATE 或 DELETE 上直接使用 `LIMIT`。上游故障期间积压大量 pending 时，分批限制了单条语句的锁范围与死元组量。

过期清扫把 `created_at` 早于墙的 pending 行迁移为 expired，把每个返回行按 expired 归档，并循环直到某批不足；每个归档行减少 pending 指标。认领为最多 64 条到期行把 `next_at` 推进到 `now + request_timeout + 500 ms`（`claimReserveBuffer` 常量），这些行按 `ORDER BY next_at` 选取并加 `FOR UPDATE SKIP LOCKED`，随后逐行提交给池。`SKIP LOCKED` 让并发认领者或重叠 tick 取互不相交的行集而不阻塞。预留防止重复认领：把 `next_at` 推过请求超时让在途行对下一个 tick 不可见；若 worker 在投递中途死亡，预留到期后该行重新可认领。没有 `running` 状态；在途去重仅靠 `next_at`。

## Worker 执行

`execute` 从持久化的 `created_at` 观测入队到分发的延迟（`markpost.delivery.duration`），按主键取文章、按 ID 与用户取渠道，然后调用发送器。成功发送把尝试按 delivered 归档，`last_error` 与 `error_category` 为空，减少 pending，并增加 `markpost.delivery.dispatched_total`。发送或查询错误进入 `handleSendError`。`PostDeliveryService` 构建飞书卡片并调用 `FeishuClient`，后者施加配置的请求超时，并把非 2xx 响应与飞书业务码分类为 `DeliveryError` 类别。`SendTest` 发送一张固定诊断卡片，让用户无需发布文章即可验证 webhook；它是发射后不管的，绝不进入队列或写历史。

`ArchiveAndDelete` 是一个事务：插入历史行（复制 `created_at` 与失败字段）并删除尝试行，使终态历史与尝试移除原子化。

**Webhook URL 安全。** `webhook_url` 是用户可控的服务器端请求目标。用户与管理员两条路径的渠道创建与更新都运行 `ValidateChannelSSRF`：仅 http/https；主机不得是私有、回环、链路本地（含云元数据 169.254.0.0/16）、未指定或组播地址；每个 DNS 解析地址都必须通过同样的检查，以挫败 DNS rebinding。违规返回 `webhook_url_forbidden`（422）。

## 重试、退避与过期墙

### 退避序列

重试序列硬编码在 `internal/service/delivery/backoff.go`：1 分、5 分、10 分、20 分。每项是失败尝试之后的延迟；第一次尝试在认领时立即发生。`NextBackoff(attempts)` 返回下一次尝试之前的延迟，计数覆盖整个序列后返回 `ok = false`。最坏情况是 1 次立即尝试加 4 次重试 = 5 次尝试，在 t = 36 分耗尽：尝试发生在 0、1 分、6 分、16 分与 36 分。序列硬编码是因为发送路径没有按渠道的重试调优面；改变它需要改代码并发布。

### 过期墙

墙为 `round_up_to_10min(sum(sequence))`：1 + 5 + 10 + 20 = 36 分向上取整为 40 分。4 分钟余量让 36 分的最后一次重试不与墙相撞。`computeExpiryWall` 是包级函数；墙不对运维者开放调节。当 `created_at + wall` 过去时仍为 pending 的投递由调度器清扫迁移为 expired。

### 终态

`failed` 与 `expired` 是不同状态，让用户能区分“我们试过了一切”与“我们没时间了”；在该序列下，只有调度器停滞时 `expired` 才有意义。

### 错误分类

`DeliveryError` 为每个发送失败包装一个 `ErrorCategory` 与一个 `Retryable` 决定；`Error()` 与 `Unwrap()` 转发给原因错误，因此 `last_error` 文本不变。分类有三个消费者：重试策略、`markpost.delivery.failed_total` 的类别标签，以及 `delivery_history.error_category` 上的管理员历史过滤。

| 类别                      | 来源                                                | 可重试 | 含义                                           |
| ------------------------- | --------------------------------------------------- | ------ | ---------------------------------------------- |
| `card_rejected`           | 飞书业务码 11246                                    | 否     | 卡片内容被拒（例如无效的图片 key）             |
| `upstream_client_error`   | 除 429 外的 HTTP 4xx                                | 否     | webhook 配置错误或已吊销                       |
| `upstream_server_error`   | HTTP 5xx 或 429                                     | 是     | 上游故障或限流                                 |
| `upstream_business_error` | 其他任何非零飞书码                                  | 是     | 未识别的码；保守默认                           |
| `network`                 | DNS、超时、连接被拒、响应读取失败                   | 是     | 请求从未完成                                   |
| `internal`                | 文章/渠道查询、载荷序列化、请求构造、邮件读取或查询 | 混合   | 查询失败可重试；序列化、请求与邮件失败不可重试 |

飞书业务码中只有 11246 不可重试；其他所有码默认可重试，使最终可成功的消息不被丢弃。`internal` 默认可重试 —— worker 的文章与渠道查询错误不带 `DeliveryError`，回退为可重试 —— 但载荷序列化、请求构造，以及邮件卡片背后的邮件读取或查询使用 `CategoryInternal` 与 `retryable = false`，因此缺失 reader 或不可读的存储行会快速失败。

`handleSendError` 递增尝试计数，把 `last_error` 截断为 200 字节，并对错误分类（默认 `internal`、可重试）。若序列耗尽（`NextBackoff(nextAttempts - 1)` 不为 ok）或错误不可重试，尝试按 failed 连同类别归档，pending 减少，failed 计数器带类别标签增加。否则尝试被标记重试，带新计数、错误文本与 `next_at = now + backoff`。快速失败让被拒的卡片不会占用队列 36 分钟。delivered 与 expired 行携带空类别。

## 崩溃恢复与投递契约

所有 pending 状态位于 `delivery_attempts`，不在进程内存中。重启后重新运行调度器，它会重新认领每个 `next_at <= now` 的 pending 行；崩溃时唯一丢失的工作是尚未返回的在途 HTTP 调用，该行在下一个 tick 被重新认领。优雅停机（`Dispatcher.Stop`）关闭调度器并用 `StopAndWait` 排空池；在途发送要么完成并归档，要么退出并在重启后被重新认领。

投递是至少一次，而非恰好一次。worker 可能在飞书发送成功与 `ArchiveAndDelete` 提交之间崩溃；重启后该行仍为 pending，调度器重新认领它，飞书收到一张重复卡片。飞书 webhook 容忍偶发重复，且卡片内容是幂等的；恰好一次需要事务性发件箱或以幂等键为键的去重表，为每次投递的热路径增加一次写入。

## 指标

分发器通过可选的 `Metrics` 接口（`WithMetrics`）记录；`cmd/server/main.go` 把它接到 OTel 指标：

- `markpost.delivery.pending` —— `Int64UpDownCounter`；入队时 +N，每次终态迁移 −1。
- `markpost.delivery.dispatched_total` —— 每次成功发送的计数器。
- `markpost.delivery.failed_total` —— 每次失败尝试带错误类别标签的计数器。
- `markpost.delivery.duration` —— 入队到分发延迟（取自持久化的 `created_at`）的秒级直方图，在每次分发尝试（含重试）上观测；桶覆盖 0.1 秒到 3600 秒，以容纳 36 分钟重试尾部与 40 分钟墙。

## 配置

`[delivery]` 默认值位于 `backend/config.example.toml`：`body_preview_chars = 200`、`request_timeout = "5s"`、`workers = 32`、`queue_size = 1024`、`scan_interval = "1s"`、`history_retention = "168h"`。重试序列与过期墙硬编码在 `backoff.go`。`workers = 32` 在 300 ms 响应下覆盖 116 任务/秒（32 / 0.3 ≈ 106/秒）；`queue_size = 1024` 增加突发余量；`scan_interval = 1s` 在延迟与每秒一次带索引查询之间平衡；`history_retention = 168h` 与文章保留期一致，使 join 能找到存活文章。所有值经 `MARKPOST_DELIVERY__*` 映射环境变量。
