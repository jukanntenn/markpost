# 数据库

[English](database.md) | 中文

PostgreSQL 17 是唯一支持的数据库（`db.driver` 只接受 `postgresql`）。`backend/internal/infra/migrations/` 下的版本化 SQL 迁移是 schema 的真源，并内嵌进二进制；`backend/internal/domain/` 下的 GORM model 镜像列定义，但每次 schema 变更由迁移拥有。`infra.New` 用 GORM 的 pgx v5 驱动打开连接，不做迁移；部署在 `serve` 前运行 `markpost migrate up`。配置优先级归 [configuration.zh.md](configuration.zh.md) 所有；投递队列的索引与调优见 [delivery.zh.md](delivery.zh.md)。

## 表

| 表                  | 用途与非显而易见的契约                                                                                                                                                                                                                                                                                                                                                                                                   |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `users`             | 密码、GitHub OAuth 与 OpenID Connect 账户。`email` 仅非空时唯一（部分唯一索引 `WHERE email <> ''`）；`username`、`post_key`、可空的 `github_id` 以及已绑定的 OpenID Connect 身份 `(oidc_issuer, oidc_sub)` 唯一。`role` 为 `admin` 或 `user`；`vip` 是持久荣誉标志；`token_version` 是强制下线纪元；可空的 `retention_days` 同时驱动 posts 与 `delivery_history` 的清理窗口（NULL 继承，0 永久保留，1–3650 保留 N 天）。 |
| `posts`             | Markdown 文档与邮件文章（`kind` 为 `markdown` 或 `email`，带 CHECK 约束）。`qid` 是唯一公开标识；`body` 使用 lz4 TOAST；`user_id` 是指向 `users` 的带索引外键，`ON DELETE CASCADE`；时间戳 NOT NULL 且有数据库默认值。                                                                                                                                                                                                   |
| `post_emails`       | `kind = email` 文章的 1:1 邮件半边，在同一事务内插入。`post_id` 是主键且 `ON DELETE CASCADE`；`user_id` 同样级联；`(user_id, message_id)` 仅在 `message_id <> ''` 时唯一，因此 SMTP 重试能找到第一篇文章，空 `Message-ID` 则豁免；`raw_mime` 使用 lz4 TOAST；`notify_type` 为 `info`、`success`、`warning` 或 `failure`；时间戳可空且无默认值。字段来源见 [email-posts.zh.md](email-posts.zh.md)。                       |
| `delivery_channels` | 投递渠道配置；显式表名。`configuration` 是存放 JSON 的 `text`，不是 JSON 列；`keywords` 存放过滤表达式；`user_id` 级联。见 [delivery.zh.md](delivery.zh.md) 与 [keyword-filter.zh.md](keyword-filter.zh.md)。                                                                                                                                                                                                            |
| `delivery_attempts` | 热投递队列；行最多存活 40 分钟过期墙。指向 `users`、`posts` 与 `delivery_channels` 的外键均为 `ON DELETE CASCADE`；待处理部分索引与 fillfactor/autovacuum 选项见 [delivery.zh.md](delivery.zh.md)。                                                                                                                                                                                                                      |
| `delivery_history`  | 冷终态归档，按历史窗口保留。`user_id`、`post_id` 与 `channel_id` 可空且 `ON DELETE SET NULL`；`error_category` 携带分类后的失败类别；索引与保留策略见 [delivery.zh.md](delivery.zh.md)。                                                                                                                                                                                                                                 |
| `refresh_tokens`    | JWT 认证的哈希 refresh token。`id` 为 `bigint`；`user_id` 有索引但无外键（应用层清理）；`token_hash` 唯一；`revoked` 标记软吊销，`revoked_at` 为其盖章以支持轮换宽限期（NULL 走严格路径）；过期且已吊销的行由周期性清理物理删除。见 [auth.zh.md](auth.zh.md)。                                                                                                                                                           |
| `token_blacklist`   | 一次写入的黑名单 JWT 哈希。`id` 为 `bigint`；`token_hash` 唯一且有索引；`expires_at` 有索引供清理使用；行从不更新。                                                                                                                                                                                                                                                                                                      |
| `audit_logs`        | 只追加的管理员写操作记录。`id` 为 `bigserial`；`metadata` 为 `jsonb`；`actor_id` 无外键；索引服务 actor/created/target 过滤以及复合 `(action                                                                                                                                                                                                                                                                             | target | actor, created_at)` 读取。 |
| `settings`          | 以 `key` 为键的运行时策略开关，值为 `jsonb`，`updated_by` 可空，另有 `updated_at`。播种的 `vip` 行处于启用状态；`vip_retention_days` 共用此表。                                                                                                                                                                                                                                                                          |

## Schema 约定

- **标识符。** 主键为 `bigint` 自增 `id` 列（即使 Go 字段为 `int`），`post_emails.post_id`（文章外键）、`settings.key`（文本）与 `audit_logs.id`（`bigserial`）除外。
- **时间戳。** 业务表带 `created_at` 与 `updated_at`，类型为 `timestamptz NOT NULL DEFAULT now()`；`token_blacklist` 一次写入，只有 `created_at`；`post_emails` 的时间戳可空且无默认值。
- **无软删除。** 行用 `DELETE` 移除；refresh token 的软吊销是普通列，过期且已吊销的行被物理清理。
- **外键。** GORM 关联产生数据库外键；像 `refresh_tokens.user_id` 这样的裸 ID 引用没有外键，由应用层清理。生命周期有界的 `delivery_attempts` 级联删除；长寿命的 `delivery_history` 使用 `SET NULL`，使用户删除不会锁住巨大行集。
- **状态编码。** 投递状态为 `smallint`，底层是 Go `int8` 枚举；数值映射永远只允许追加（见 [delivery.zh.md](delivery.zh.md)）。
- **迁移。** Schema 变更只针对 PostgreSQL，成对提供版本化 SQL；绝不编辑已应用的迁移，每个 GORM tag 变更都配一个迁移。非默认表名声明 `TableName()`。

## 连接（DSN）

`internal/infra/db.go` 用 pgx v5 打开 GORM 的 postgres 驱动，绝不用 lib/pq。迁移执行器经 golang-migrate 打开自己的 `lib/pq` 连接池，使关键词与 URL 两种 DSN 形式解析一致。两种形式处处可用：libpq 关键词-值（`host=... user=... password=... dbname=... sslmode=...`）、URL（`postgres://user:pass@host:5432/dbname?sslmode=...`），以及把 `host` 指向套接字目录的 Unix socket。密码含 `/` 时排除 userinfo 段，改为把凭据放在查询参数里；`backend/config.example.toml` 列出接受的形式。

`sslmode` 是拓扑选择：私有网络或 Unix socket 用 `disable`，不校验证书的 TLS 用 `require`，校验证书用 `verify-full`（跨网络生产推荐；配合 Cloudflare Full strict 合上 CDN 与源站之间的加密闭环 —— 见 [cloudflare.zh.md](cloudflare.zh.md)）。

`db.timezone`（IANA 名称，默认 `UTC`）把写入、读取与 `time.Now()` 钉在同一时区，无论进程 `TZ` 或服务器默认值如何：`time.Local` 设为该时区，DSN 中注入 `timezone=<zone>` 参数（除非已存在），pgx 驱动把它作为会话时区应用到每条池化连接，GORM 的 `NowFunc` 以同一时区为自动时间戳盖章。时区名在启动时经 `time.LoadLocation` 校验，非法即快速失败；二进制内嵌 `time/tzdata`，因为运行镜像不带时区数据库。

连接池上限为 25 个打开连接、10 个空闲连接与 30 分钟连接寿命。密码遵循标准配置优先级（环境变量高于 TOML，TOML 高于内置默认值），因此生产在 `config.toml` 中放占位符，真实值经 `MARKPOST_DB__DSN` 提供。

## PostgreSQL 调优

五个服务器 GUC 以 `-c` 标志施加在 postgres 服务命令上，落在生产 Ansible 模板（`devops/ansible/templates/docker-compose.yml.j2`）与开发 compose（`devops/docker-compose.yml`），在镜像 initdb 默认值之上分层覆盖。

| GUC                    | 取值   | 缘由                                                               |
| ---------------------- | ------ | ------------------------------------------------------------------ |
| `shared_buffers`       | 256 MB | 2 GB 的机器与 Caddy、Go、Next.js 共享；256 MB 给 OS 缓存留出空间。 |
| `effective_cache_size` | 1 GB   | 向规划器提示共享缓冲区加 OS 缓存。                                 |
| `maintenance_work_mem` | 128 MB | Vacuum 与索引维护工作区。                                          |
| `max_connections`      | 50     | 在连接池 25 个打开连接之上留余量。                                 |
| `synchronous_commit`   | `off`  | 约 0.12 次/秒的短寿命内容让崩溃窗口可接受，且不会带来不一致。      |

`shared_buffers` 与 `max_connections` 是 postmaster 上下文，需要重启；其余可重载。备份档位激活时，同一模板追加三个归档 GUC：`archive_mode=on`、`archive_command=pgbackrest --stanza=markpost archive-push %p` 与 `archive_timeout=300`（每五分钟强制切段，使 RPO 保持在五分钟内）。`archive_mode` 是 postmaster 上下文，随容器重建生效；归档与恢复由 [backup.zh.md](backup.zh.md) 拥有。

Postgres TOAST 会压缩并外置存储任何超过约 2 KB 的 `text` 值。`posts.body` 与 `post_emails.raw_mime` 使用 lz4 TOAST 压缩器而非 pglz，因为 lz4 在相近压缩比下解压快约三倍；`SET COMPRESSION lz4` 语句位于版本化迁移中，只获取一次排他锁，且只改元数据 —— 现有行保持先前的压缩直至被重写，因此维护窗口内的一次性 `VACUUM FULL` 可为它们翻新（刻意不自动化）。决策理由见[读路径性能优化 RFC（决策记录）](../.agents/rfcs/implemented/architecture/2026-07-09-read-path-performance-pass.zh.md)。

Postgres 作为同级容器运行，数据位于 `pgdata` 命名卷；Go 经共享的 `/var/run/postgresql` 卷通过 Unix domain socket 连接（`host=/var/run/postgresql ... sslmode=disable`），该镜像默认目录让 entrypoint 拥有其权限。

## 存储估算

“每用户每天至多 1000 篇”是硬上限，不是均值；通知与临时分享工具每用户每天只见个位数篇文章。按保守均值每用户每天 10 篇：10,000 用户 × 每天 10 篇 × 32 KB × 7 天 = 22.4 GB 原始数据；×1.3 行与索引开销 ≈ 29 GB；经 TOAST 压缩（32 KB → 约 12 KB）后磁盘占用 ≈ 11 GB。投递表另加约 4.2 GB（见 [delivery.zh.md](delivery.zh.md)）。两者都能放进 40 GB 磁盘；升级阶梯 —— lz4、应用层 gzip 进 `bytea`、再到冷数据下沉 —— 记录在 RFC 中。
