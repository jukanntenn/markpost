# 数据库 Schema

[English](database-schema.md) | 中文

本文档描述 markpost 的当前数据库 schema。schema 由 `internal/domain/` 中的 GORM model struct 定义，并通过 `golang-migrate` 的版本化 SQL 迁移管理（内嵌于二进制的 `internal/infra/migrations/`）。PostgreSQL 17 是唯一支持的数据库。下文的类型描述采用 PostgreSQL 语义。

<a id="entity-relationship-diagram"></a>

## 实体关系图

```mermaid
erDiagram
    users ||--o{ posts : "has"
    posts ||--|| post_emails : "message"
    users ||--o{ channels : "has"
    users ||--o{ refresh_tokens : "references"

    users {
        int id PK
        string email UK
        string username UK
        string role
    }

    posts {
        int id PK
        string qid UK
        int user_id FK
    }

    post_emails {
        int post_id PK
        int user_id FK
        string message_id
        binary raw_mime
    }

    refresh_tokens {
        int64 id PK
        int user_id
        string token_hash UK
    }

    token_blacklist {
        int64 id PK
        string token_hash UK
    }

    channels {
        int id PK
        int user_id FK
        string kind
        string name
        bool enabled
        json configuration
        text keywords
    }
```

> **注**：`refresh_tokens.user_id` 逻辑上引用 `users.id`，但没有数据库级外键约束。

<a id="tables"></a>

## 数据表

<a id="users"></a>

### `users`

定义于 `internal/domain/user/user.go`。存储用户账户，同时支持密码认证与 GitHub OAuth 认证。

| Go 字段           | 数据库列            | 类型                   | 可空 | 默认值   | 约束   | 说明                                                                                                                                                         |
| ----------------- | ------------------- | ---------------------- | ---- | -------- | ------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `ID`              | `id`                | integer auto-increment | 否   | —        | PK     | 主键                                                                                                                                                         |
| `Email`           | `email`             | varchar                | 否   | —        | unique | 用户邮箱地址                                                                                                                                                 |
| `Username`        | `username`          | varchar                | 否   | —        | unique | 登录用的唯一用户名                                                                                                                                           |
| `Name`            | `name`              | varchar                | 是   | —        | —      | 显示名                                                                                                                                                       |
| `Password`        | `password_hash`     | varchar                | 是   | —        | —      | Bcrypt 哈希密码；OAuth-only 用户为空                                                                                                                         |
| `AvatarURL`       | `avatar_url`        | varchar                | 是   | —        | —      | 个人头像 URL，通常来自 GitHub                                                                                                                                |
| `PostKey`         | `post_key`          | varchar                | 否   | —        | unique | 供外部工具创建文章的 API key                                                                                                                                 |
| `GitHubID`        | `github_id`         | bigint                 | 是   | —        | unique | OAuth 绑定用的 GitHub 用户 ID                                                                                                                                |
| `Role`            | `role`              | varchar                | 否   | `'user'` | —      | 用户角色。取值：`'admin'`、`'user'`                                                                                                                          |
| `IsActive`        | `is_active`         | boolean                | 否   | `true`   | —      | 账户是否启用                                                                                                                                                 |
| `IsEmailVerified` | `is_email_verified` | boolean                | 否   | `false`  | —      | 邮箱是否已验证                                                                                                                                               |
| `VIP`             | `vip`               | boolean                | 否   | `false`  | —      | 持久的用户荣誉标记（迁移 `000008_user_vip`）                                                                                                                 |
| `RetentionDays`   | `retention_days`    | integer                | 是   | —        | —      | 按用户历史保留策略（迁移 `000010_user_retention`）：NULL 继承各表全局配置，0 永久保存，1–3650 保留 N 天——一个值同时驱动 posts 与 delivery_history 的清理窗口 |
| `LastLoginAt`     | `last_login_at`     | timestamp              | 是   | —        | —      | 最近一次成功登录的时间戳                                                                                                                                     |
| `TokenVersion`    | `token_version`     | bigint                 | 否   | `0`      | —      | 强制下线用的令牌失效纪元                                                                                                                                     |
| `CreatedAt`       | `created_at`        | timestamp              | 否   | `now()`  | —      | 记录创建时间（自动）                                                                                                                                         |
| `UpdatedAt`       | `updated_at`        | timestamp              | 否   | `now()`  | —      | 记录最后更新时间（自动）                                                                                                                                     |

<a id="posts"></a>

### `posts`

定义于 `internal/domain/post/post.go`。存储两种 kind 的用户文章：Markdown 文档（`kind = markdown`）与邮件（`kind = email`）。

| Go 字段     | 数据库列     | 类型                   | 可空 | 默认值       | 约束                                   | 说明                                                                                     |
| ----------- | ------------ | ---------------------- | ---- | ------------ | -------------------------------------- | ---------------------------------------------------------------------------------------- |
| `ID`        | `id`         | integer auto-increment | 否   | —            | PK                                     | 主键                                                                                     |
| `QID`       | `qid`        | varchar                | 否   | —            | unique                                 | 带前缀的唯一公开标识，供外部引用                                                         |
| `Title`     | `title`      | varchar                | 否   | —            | —                                      | 文章标题                                                                                 |
| `Body`      | `body`       | text                   | 否   | —            | —                                      | Markdown 文档，或邮件文章的纯文本摘要                                                    |
| `Kind`      | `kind`       | varchar(32)            | 否   | `'markdown'` | CHECK：`markdown` 或 `email`           | 文章 kind；邮件文章对应一行 `post_emails`（见 [email-posts.zh.md](./email-posts.zh.md)） |
| `UserID`    | `user_id`    | integer                | 否   | —            | FK → `users`，ON DELETE CASCADE，index | 文章作者                                                                                 |
| `CreatedAt` | `created_at` | timestamp              | 否   | `now()`      | —                                      | 记录创建时间（自动）                                                                     |
| `UpdatedAt` | `updated_at` | timestamp              | 否   | `now()`      | —                                      | 记录最后更新时间（自动）                                                                 |

<a id="post_emails"></a>

### `post_emails`

定义于 `internal/domain/post/email.go`。邮件文章的邮件部分：每个 `kind = email` 的文章恰好一行，保存存储的邮件及其页面与飞书卡片要展示的头部字段。它与文章在同一事务中插入（`CreateEmail`）。各字段的来源规定于 [email-posts.zh.md](./email-posts.zh.md)。

| Go 字段       | 数据库列       | 类型        | 可空 | 默认值   | 约束                                           | 说明                                                                                                |
| ------------- | -------------- | ----------- | ---- | -------- | ---------------------------------------------- | --------------------------------------------------------------------------------------------------- |
| `PostID`      | `post_id`      | integer     | 否   | —        | PK，FK → `posts`，ON DELETE CASCADE            | 这封邮件所属的文章                                                                                  |
| `UserID`      | `user_id`      | integer     | 否   | —        | FK → `users`，ON DELETE CASCADE                | 归属用户；与 `message_id` 一起，在 `message_id <> ''` 的行上唯一（`post_emails_user_message_uidx`） |
| `MessageID`   | `message_id`   | text        | 否   | `''`     | —                                              | 去掉尖括号的 `Message-ID`；邮件没有该字段时为空                                                     |
| `RawMIME`     | `raw_mime`     | bytea       | 否   | —        | lz4 列压缩                                     | 存储的 RFC 5322 邮件                                                                                |
| `Subject`     | `subject`      | text        | 否   | `''`     | —                                              | 完整主题，不同于被截断的 `posts.title`                                                              |
| `FromName`    | `from_name`    | text        | 否   | `''`     | —                                              | 发件人显示名                                                                                        |
| `FromAddress` | `from_address` | text        | 否   | `''`     | —                                              | 发件人地址                                                                                          |
| `ToAddrs`     | `to_addrs`     | text        | 否   | `''`     | —                                              | 页面展示形式的 `To`，以逗号分隔                                                                     |
| `CcAddrs`     | `cc_addrs`     | text        | 否   | `''`     | —                                              | 页面展示形式的 `Cc`，以逗号分隔                                                                     |
| `SentAt`      | `sent_at`      | timestamptz | 是   | —        | —                                              | `Date` 头部；缺失时为 NULL                                                                          |
| `NotifyType`  | `notify_type`  | varchar(16) | 否   | `'info'` | CHECK：`info`、`success`、`warning`、`failure` | 中继赋予的严重级别；决定飞书卡片标题栏的颜色                                                        |
| `CreatedAt`   | `created_at`   | timestamptz | 否   | —        | —                                              | 记录创建时间（自动）                                                                                |
| `UpdatedAt`   | `updated_at`   | timestamptz | 否   | —        | —                                              | 记录最后更新时间（自动）                                                                            |

<a id="refresh_tokens"></a>

### `refresh_tokens`

定义于 `internal/domain/user/token.go`。存储 JWT 认证用的刷新令牌哈希。记录创建后**软吊销**（`revoked=true`）；行保留用于刷新令牌盗窃重用检测（见 [auth.md](../auth.zh.md) §2.2-2.3）。已过期且已吊销的行由定期清理物理删除。

显式表名：`refresh_tokens`。

| Go 字段     | 数据库列     | 类型                  | 可空 | 默认值  | 约束   | 说明                                                                                    |
| ----------- | ------------ | --------------------- | ---- | ------- | ------ | --------------------------------------------------------------------------------------- |
| `ID`        | `id`         | bigint auto-increment | 否   | —       | PK     | 主键                                                                                    |
| `UserID`    | `user_id`    | integer               | 否   | —       | index  | 归属用户（无 FK 约束；清理由应用层处理）                                                |
| `TokenHash` | `token_hash` | varchar               | 否   | —       | unique | 刷新令牌的 SHA256 哈希                                                                  |
| `Revoked`   | `revoked`    | boolean               | 否   | `false` | —      | 吊销标记。`true` 表示已吊销（用于刷新令牌盗窃重用检测，见 [auth.md](../auth.zh.md) §2） |
| `RevokedAt` | `revoked_at` | timestamptz           | 是   | —       | —      | 吊销发生时间（驱动轮换宽限窗口判定，见 [auth.md](../auth.zh.md) §2.5）；NULL 走严格路径 |
| `ExpiresAt` | `expires_at` | timestamp             | 否   | —       | —      | 令牌过期时间                                                                            |
| `CreatedAt` | `created_at` | timestamp             | 否   | `now()` | —      | 记录创建时间（自动）                                                                    |

<a id="token_blacklist"></a>

### `token_blacklist`

定义于 `internal/domain/user/token.go`。存储登出与吊销用的 JWT 哈希黑名单。只写——记录只创建与过期，永不更新。

显式表名：`token_blacklist`。

| Go 字段     | 数据库列     | 类型                  | 可空 | 默认值  | 约束         | 说明                                 |
| ----------- | ------------ | --------------------- | ---- | ------- | ------------ | ------------------------------------ |
| `ID`        | `id`         | bigint auto-increment | 否   | —       | PK           | 主键                                 |
| `TokenHash` | `token_hash` | varchar               | 否   | —       | unique,index | 被拉黑 JWT 的哈希                    |
| `ExpiresAt` | `expires_at` | timestamp             | 否   | —       | index        | 令牌过期时间；用于过期条目的定期清理 |
| `CreatedAt` | `created_at` | timestamp             | 否   | `now()` | —            | 记录创建时间（自动）                 |

<a id="channels"></a>

### `channels`

定义于 `internal/domain/delivery/delivery.go`。存储投递渠道配置，用于把文章通知推送到外部服务。

| Go 字段         | 数据库列        | 类型                   | 可空 | 默认值  | 约束                                   | 说明                                                                                          |
| --------------- | --------------- | ---------------------- | ---- | ------- | -------------------------------------- | --------------------------------------------------------------------------------------------- |
| `ID`            | `id`            | integer auto-increment | 否   | —       | PK                                     | 主键                                                                                          |
| `UserID`        | `user_id`       | integer                | 否   | —       | FK → `users`，ON DELETE CASCADE，index | 归属用户                                                                                      |
| `Kind`          | `kind`          | varchar(32)            | 否   | —       | —                                      | 渠道类型。取值：`'feishu'`                                                                    |
| `Name`          | `name`          | varchar                | 否   | `''`    | —                                      | 人类可读的渠道名                                                                              |
| `Enabled`       | `enabled`       | boolean                | 否   | `true`  | —                                      | 渠道是否启用                                                                                  |
| `Configuration` | `configuration` | text                   | 否   | `'{}'`  | —                                      | JSON 编码的渠道配置（如飞书 `webhook_url`、`card_link_url`）                                  |
| `Keywords`      | `keywords`      | text                   | 否   | `''`    | —                                      | 决定是否推送文章的过滤表达式（写入时校验；见 [keyword-filter.zh.md](./keyword-filter.zh.md)） |
| `CreatedAt`     | `created_at`    | timestamp              | 否   | `now()` | —                                      | 记录创建时间（自动）                                                                          |
| `UpdatedAt`     | `updated_at`    | timestamp              | 否   | `now()` | —                                      | 记录最后更新时间（自动）                                                                      |

<a id="design-conventions"></a>

## 设计约定

<a id="1-primary-keys"></a>

### 1. 主键

所有表使用自增整数主键。业务表（`users`、`posts`、`post_emails`、`channels`）用 `int`。令牌与安全表（`refresh_tokens`、`token_blacklist`）用 `int64`，以承载更高的写入量。

<a id="2-timestamps"></a>

### 2. 时间戳

业务表同时含 `created_at` 与 `updated_at`，由 GORM 自动填充（`autoCreateTime` / `autoUpdateTime`）。只写表（`token_blacklist`）只有 `created_at`——其记录创建后永不修改。`refresh_tokens` 的行创建时写一次，之后仅被软吊销修改（`revoked`、`revoked_at`）。

<a id="3-no-soft-delete"></a>

### 3. 无软删除

所有表均不用软删除。记录通过 `DELETE` 语句永久移除。

<a id="4-foreign-keys-and-cascading-deletes"></a>

### 4. 外键与级联删除

GORM 关联字段（如 `Post.User`、`Channel.User`）定义 `ON DELETE CASCADE`，在数据库层强制引用完整性。无 GORM 关联的裸 ID 引用（如 `RefreshToken.UserID`）不带外键约束——清理由应用层处理。

<a id="5-postgresql-only"></a>

### 5. 仅 PostgreSQL

PostgreSQL 17 是唯一支持的数据库。schema 完全通过版本化 SQL 迁移（`internal/infra/migrations/`）管理。GORM struct tag 记录 model 的列元数据，但不驱动 schema 变更。

<a id="6-schema-migration"></a>

### 6. Schema 迁移

schema 变更通过 `golang-migrate` 与 `internal/infra/migrations/` 中的版本化 SQL 文件（内嵌于二进制）应用。部署时在 `serve` 前运行 `markpost migrate up`。`infra.New(dsn)` 只打开连接，不迁移。

<a id="7-table-naming"></a>

### 7. 表命名

没有显式 `TableName()` 方法的表使用 GORM 默认复数命名（如 `users`、`posts`、`channels`）。定义了 `TableName()` 的表在 model struct 中显式指定表名（如 `refresh_tokens`、`token_blacklist`、`post_emails`）。

---

<a id="database-connection-dsn"></a>

## 数据库连接（DSN）

Schema 设计只管表结构。数据库连接（DSN 格式）见 [dsn.zh.md](./dsn.zh.md)。
