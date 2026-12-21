# Database Schema

English | [中文](database-schema.zh.md)

This document describes the current database schema for Markpost. The schema is defined through GORM model structs in `internal/domain/` and managed via versioned SQL migrations with `golang-migrate` (embedded in the binary at `internal/infra/migrations/`). PostgreSQL 17 is the only supported database. Type descriptions below use PostgreSQL semantics.

## Entity Relationship Diagram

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

> **Note:** `refresh_tokens.user_id` references `users.id` logically but has no database-level foreign key constraint.

## Tables

### `users`

Defined in `internal/domain/user/user.go`. Stores user accounts with support for both password-based and GitHub OAuth authentication.

| Go Field          | DB Column           | Type                   | Nullable | Default  | Constraints | Description                                                                                                                                                                                                                |
| ----------------- | ------------------- | ---------------------- | -------- | -------- | ----------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ID`              | `id`                | integer auto-increment | no       | —        | PK          | Primary key                                                                                                                                                                                                                |
| `Email`           | `email`             | varchar                | no       | —        | unique      | User email address                                                                                                                                                                                                         |
| `Username`        | `username`          | varchar                | no       | —        | unique      | Unique username for login                                                                                                                                                                                                  |
| `Name`            | `name`              | varchar                | yes      | —        | —           | Display name                                                                                                                                                                                                               |
| `Password`        | `password_hash`     | varchar                | yes      | —        | —           | Bcrypt-hashed password; empty for OAuth-only users                                                                                                                                                                         |
| `AvatarURL`       | `avatar_url`        | varchar                | yes      | —        | —           | Profile avatar URL, typically from GitHub                                                                                                                                                                                  |
| `PostKey`         | `post_key`          | varchar                | no       | —        | unique      | API key for creating posts via external tools                                                                                                                                                                              |
| `GitHubID`        | `github_id`         | bigint                 | yes      | —        | unique      | GitHub user ID for OAuth binding                                                                                                                                                                                           |
| `Role`            | `role`              | varchar                | no       | `'user'` | —           | User role. Values: `'admin'`, `'user'`                                                                                                                                                                                     |
| `IsActive`        | `is_active`         | boolean                | no       | `true`   | —           | Whether the account is active                                                                                                                                                                                              |
| `IsEmailVerified` | `is_email_verified` | boolean                | no       | `false`  | —           | Whether the email has been verified                                                                                                                                                                                        |
| `VIP`             | `vip`               | boolean                | no       | `false`  | —           | Durable per-user honorific (migration `000008_user_vip`)                                                                                                                                                                   |
| `RetentionDays`   | `retention_days`    | integer                | yes      | —        | —           | Per-user history retention policy (migration `000010_user_retention`): NULL inherits each table's global config, 0 keeps forever, 1–3650 keeps N days — one value drives both the posts and delivery_history prune windows |
| `LastLoginAt`     | `last_login_at`     | timestamp              | yes      | —        | —           | Timestamp of last successful login                                                                                                                                                                                         |
| `TokenVersion`    | `token_version`     | bigint                 | no       | `0`      | —           | Token invalidation epoch for forced logout                                                                                                                                                                                 |
| `CreatedAt`       | `created_at`        | timestamp              | no       | `now()`  | —           | Record creation time (auto)                                                                                                                                                                                                |
| `UpdatedAt`       | `updated_at`        | timestamp              | no       | `now()`  | —           | Record last update time (auto)                                                                                                                                                                                             |

### `posts`

Defined in `internal/domain/post/post.go`. Stores user posts of both kinds: Markdown documents (`kind = markdown`) and email messages (`kind = email`).

| Go Field    | DB Column    | Type                   | Nullable | Default      | Constraints                            | Description                                                                             |
| ----------- | ------------ | ---------------------- | -------- | ------------ | -------------------------------------- | --------------------------------------------------------------------------------------- |
| `ID`        | `id`         | integer auto-increment | no       | —            | PK                                     | Primary key                                                                             |
| `QID`       | `qid`        | varchar                | no       | —            | unique                                 | Unique public identifier with `p-` prefix for external references                       |
| `Title`     | `title`      | varchar                | no       | —            | —                                      | Post title                                                                              |
| `Body`      | `body`       | text                   | no       | —            | —                                      | Markdown document, or the plain-text excerpt of an email post                           |
| `Kind`      | `kind`       | varchar(32)            | no       | `'markdown'` | CHECK: `markdown` or `email`           | Post kind; an email post has one `post_emails` row ([email-posts.md](./email-posts.md)) |
| `UserID`    | `user_id`    | integer                | no       | —            | FK → `users`, ON DELETE CASCADE, index | Author of the post                                                                      |
| `CreatedAt` | `created_at` | timestamp              | no       | `now()`      | —                                      | Record creation time (auto)                                                             |
| `UpdatedAt` | `updated_at` | timestamp              | no       | `now()`      | —                                      | Record last update time (auto)                                                          |

### `post_emails`

Defined in `internal/domain/post/email.go`. The email half of an email post: exactly one row per post with `kind = email`, holding the stored message and the header fields its page and Feishu card show. It is inserted in the same transaction as its post (`CreateEmail`). Where each field comes from is specified in [email-posts.md](./email-posts.md).

| Go Field      | DB Column      | Type        | Nullable | Default  | Constraints                                    | Description                                                                                       |
| ------------- | -------------- | ----------- | -------- | -------- | ---------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| `PostID`      | `post_id`      | integer     | no       | —        | PK, FK → `posts`, ON DELETE CASCADE            | The post this message belongs to                                                                  |
| `UserID`      | `user_id`      | integer     | no       | —        | FK → `users`, ON DELETE CASCADE                | Owning user; with `message_id`, unique where `message_id <> ''` (`post_emails_user_message_uidx`) |
| `MessageID`   | `message_id`   | text        | no       | `''`     | —                                              | `Message-ID` without angle brackets; empty when the message has none                              |
| `RawMIME`     | `raw_mime`     | bytea       | no       | —        | lz4 column compression                         | The stored RFC 5322 message                                                                       |
| `Subject`     | `subject`      | text        | no       | `''`     | —                                              | The whole subject, unlike the truncated `posts.title`                                             |
| `FromName`    | `from_name`    | text        | no       | `''`     | —                                              | Sender display name                                                                               |
| `FromAddress` | `from_address` | text        | no       | `''`     | —                                              | Sender address                                                                                    |
| `ToAddrs`     | `to_addrs`     | text        | no       | `''`     | —                                              | `To` as the page shows it, comma-separated                                                        |
| `CcAddrs`     | `cc_addrs`     | text        | no       | `''`     | —                                              | `Cc` as the page shows it, comma-separated                                                        |
| `SentAt`      | `sent_at`      | timestamptz | yes      | —        | —                                              | `Date` header; NULL when absent                                                                   |
| `NotifyType`  | `notify_type`  | varchar(16) | no       | `'info'` | CHECK: `info`, `success`, `warning`, `failure` | Severity the relay assigned; decides the Feishu card's header colour                              |
| `CreatedAt`   | `created_at`   | timestamptz | no       | —        | —                                              | Record creation time (auto)                                                                       |
| `UpdatedAt`   | `updated_at`   | timestamptz | no       | —        | —                                              | Record last update time (auto)                                                                    |

### `refresh_tokens`

Defined in `internal/domain/user/token.go`. Stores hashed refresh tokens for JWT authentication. Records are created and **soft-revoked** (`revoked=true`); the rows are kept for refresh-token theft reuse detection (see [auth.md](../auth.md) §2.2-2.3). Rows that are both expired and revoked are physically deleted by periodic cleanup.

Explicit table name: `refresh_tokens`.

| Go Field    | DB Column    | Type                  | Nullable | Default | Constraints | Description                                                                                                                 |
| ----------- | ------------ | --------------------- | -------- | ------- | ----------- | --------------------------------------------------------------------------------------------------------------------------- |
| `ID`        | `id`         | bigint auto-increment | no       | —       | PK          | Primary key                                                                                                                 |
| `UserID`    | `user_id`    | integer               | no       | —       | index       | Owning user (no FK constraint; cleanup handled at application level)                                                        |
| `TokenHash` | `token_hash` | varchar               | no       | —       | unique      | SHA256 hash of the refresh token                                                                                            |
| `Revoked`   | `revoked`    | boolean               | no       | `false` | —           | Revocation flag. `true` marks a revoked token (for refresh-token theft reuse detection; see [auth.md](../auth.md) §2)       |
| `RevokedAt` | `revoked_at` | timestamptz           | yes      | —       | —           | When the revocation happened (drives the rotation grace window, see [auth.md](../auth.md) §2.5); NULL takes the strict path |
| `ExpiresAt` | `expires_at` | timestamp             | no       | —       | —           | Token expiration time                                                                                                       |
| `CreatedAt` | `created_at` | timestamp             | no       | `now()` | —           | Record creation time (auto)                                                                                                 |

### `token_blacklist`

Defined in `internal/domain/user/token.go`. Stores blacklisted JWT token hashes for logout and revocation. Write-once — records are created and expired, never updated.

Explicit table name: `token_blacklist`.

| Go Field    | DB Column    | Type                  | Nullable | Default | Constraints   | Description                                                  |
| ----------- | ------------ | --------------------- | -------- | ------- | ------------- | ------------------------------------------------------------ |
| `ID`        | `id`         | bigint auto-increment | no       | —       | PK            | Primary key                                                  |
| `TokenHash` | `token_hash` | varchar               | no       | —       | unique, index | Hash of the blacklisted JWT                                  |
| `ExpiresAt` | `expires_at` | timestamp             | no       | —       | index         | Token expiration; used for periodic cleanup of stale entries |
| `CreatedAt` | `created_at` | timestamp             | no       | `now()` | —             | Record creation time (auto)                                  |

### `channels`

Defined in `internal/domain/delivery/delivery.go`. Stores delivery channel configurations for pushing post notifications to external services.

| Go Field        | DB Column       | Type                   | Nullable | Default | Constraints                            | Description                                                                                                                   |
| --------------- | --------------- | ---------------------- | -------- | ------- | -------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| `ID`            | `id`            | integer auto-increment | no       | —       | PK                                     | Primary key                                                                                                                   |
| `UserID`        | `user_id`       | integer                | no       | —       | FK → `users`, ON DELETE CASCADE, index | Owning user                                                                                                                   |
| `Kind`          | `kind`          | varchar(32)            | no       | —       | —                                      | Channel type. Values: `'feishu'`                                                                                              |
| `Name`          | `name`          | varchar                | no       | `''`    | —                                      | Human-readable channel name                                                                                                   |
| `Enabled`       | `enabled`       | boolean                | no       | `true`  | —                                      | Whether the channel is active                                                                                                 |
| `Configuration` | `configuration` | text                   | no       | `'{}'`  | —                                      | JSON-encoded channel configuration (e.g. Feishu `webhook_url`, `card_link_url`)                                               |
| `Keywords`      | `keywords`      | text                   | no       | `''`    | —                                      | Filter expression for deciding whether to push a post (validated at write time; see [keyword-filter.md](./keyword-filter.md)) |
| `CreatedAt`     | `created_at`    | timestamp              | no       | `now()` | —                                      | Record creation time (auto)                                                                                                   |
| `UpdatedAt`     | `updated_at`    | timestamp              | no       | `now()` | —                                      | Record last update time (auto)                                                                                                |

## Design Conventions

### 1. Primary Keys

All tables use auto-increment integer primary keys. Business tables (`users`, `posts`, `post_emails`, `channels`) use `int`. Token and security tables (`refresh_tokens`, `token_blacklist`) use `int64` to accommodate higher write volume.

### 2. Timestamps

Business tables include both `created_at` and `updated_at` with GORM auto-population (`autoCreateTime` / `autoUpdateTime`). Write-once tables (`token_blacklist`) only have `created_at` — their records are never modified after creation. `refresh_tokens` rows are written once at creation and modified only by their soft revocation (`revoked`, `revoked_at`).

### 3. No Soft Delete

No tables use soft delete. Records are permanently removed via `DELETE` statements.

### 4. Foreign Keys and Cascading Deletes

GORM association fields (e.g., `Post.User`, `Channel.User`) define `ON DELETE CASCADE` to enforce referential integrity at the database level. Bare ID references without a GORM association (e.g., `RefreshToken.UserID`) have no foreign key constraint — cleanup is handled at the application level.

### 5. PostgreSQL Only

PostgreSQL 17 is the only supported database. Schema is managed exclusively through versioned SQL migrations (`internal/infra/migrations/`). GORM struct tags document the model's column metadata but do not drive schema changes.

### 6. Schema Migration

Schema changes are applied via `golang-migrate` with versioned SQL files in `internal/infra/migrations/` (embedded in the binary). Run `markpost migrate up` before `serve` on deploys. `infra.New(dsn)` only opens the connection; it does not migrate.

### 7. Table Naming

Tables without an explicit `TableName()` method use GORM's default pluralized naming (e.g., `users`, `posts`, `channels`). Tables that define `TableName()` specify their name explicitly in the model struct (e.g., `refresh_tokens`, `token_blacklist`, `post_emails`).

---

## Database Connection (DSN)

Schema design covers table structure only. Database connection (DSN formats) lives in [dsn.md](./dsn.md).
