# RFC: The documentation corpus is flat under docs/

Status: implemented

[English](2026-12-26-flat-documentation-corpus.md) | 中文

## Problem

当前状态参考原本住在一个独立的 `specs/` 树里，配一份手工维护的 `specs/index.md`，与 `docs/` 下的指南和标准并列。这种分裂把 [docs/AGENTS.md](../../../../docs/AGENTS.md) 的层级定义复制了一份，让 `specs/` 落在 `hdsh docs wrap` 与 `hdsh docs links` 语料之外（标准范围只覆盖 `docs/**`、README、RFC 与 skill），还让索引摘要各自漂移 —— 它的门禁脚本 `scripts/verify_specs_index.py` 已随本地 harness 一并删除，完备性无人检查。两个树里都有大量页面复述源码已经拥有的东西（路由与 DTO 目录、GORM 字段表、配置键表、复制的代码、目录树），携带变更历史（"Frozen"、带日期的测量值、"added by migration"、`KNOWN_ISSUES.md` 里的已解决条目），并陈述已经移动的事实 —— 用 `channels` 指 `delivery_channels`、用 `active.en.toml` 指 `locales/*.toml`、用 `frontend/tests/` 与 `pnpm test:e2e` 指一个 `e2e/` 工作区、描述并不存在的设计系统组件。根目录还有两个内容无处安放的文件：`PRINCIPLES.md`，一份自称已被取代的归档，其规则只部分迁入 `AGENTS.md` § Conventions；`KNOWN_ISSUES.md`，一条开放的已接受限制旁边躺着两条已解决条目。

## Decision

一棵扁平的 `docs/` 树拥有当前状态语料，`specs/` 删除。

- **扁平参考页** —— 每个子系统一页，直接放在 `docs/` 下：`api`、`auth`、`caching`（含压缩）、`cli`、`cloudflare`、`configuration`、`database`（模式、DSN、PostgreSQL 调优）、`delivery`（队列、调度、重试、恢复）、`docker`、`email-posts`、`errors`、`frontend`、`keyword-filter`、`localization`（后端消息与前端语言区域）、`markdown-rendering`、`mcp-server`、`observability`、`rate-limiting`。[docs/README.md](../../../../docs/README.zh.md) 是索引，每行一页及其拥有的事实；新增参考页须在同一变更里加行。
- **常驻文档** —— [docs/AGENTS.md](../../../../docs/AGENTS.md) 承载层级表、参考页范围（教程与参考之分；不复述源码；权威来源是 Swagger、`config.example.toml`、迁移与 `globals.css`）、链接不带行号规则、配对规则与预算。[architecture.md](../../../../docs/architecture.zh.md) 吸收后端分层；[development.md](../../../../docs/development.zh.md) 与 [testing.md](../../../../docs/testing.zh.md) 拥有环境与测试层级；[core-guidelines.md](../../../../docs/core-guidelines.zh.md) 持有 `PRINCIPLES.md` 的九条行为规则；[markdown-rendering.md](../../../../docs/markdown-rendering.zh.md) 拥有 goldmark 与清洗管线，以及 `KNOWN_ISSUES.md` 里的单波浪线删除线限制。
- **只写当前状态** —— 每页都对照代码重写：高价值事实（不变量、跨文件契约、安全规则、失败语义）修正后保留；可从源码复述的材料（路由与 DTO 目录、字段转储、配置表、复制的代码、目录树、外部文档表格、带日期的测量值）移除；历史与修订叙事移除，理由链接 RFC。
- **运维指南** —— [deployment.md](../../../../docs/deployment.zh.md) 解冻，拥有多环境参考，并把 Cloudflare 一次性设置链接到 [deployment-cloudflare.md](../../../../docs/deployment-cloudflare.zh.md)；[backup.md](../../../../docs/backup.zh.md) 吸收灾难恢复姿态；[monitoring.md](../../../../docs/monitoring.zh.md)、[email-notifications.md](../../../../docs/email-notifications.zh.md) 与 [agent-loop-runbook.md](../../../../docs/agent-loop-runbook.zh.md) 去掉带日期与事故叙事，保留精确的流程、阈值与命令。
- **预算与语料** —— `.hdsh/docs.manifest.json` 为 42 篇常驻与参考文档设定预算，每个上限都留有余量；`.hdsh/pairing.manifest.json` 去掉 `specs/` root，因为 `docs/**` 属标准范围。英文语料从约 62k 词降到约 36k 词。
- **相关记录** —— 本决定部分取代[Cloudflare 部署指南记录](2026-08-22-cloudflare-deployment-guide.zh.md)（冻结的 `deployment.md`）、[文档门禁记录](2026-08-21-documentation-gates-and-mrfc-system.zh.md)与[双语配对记录](2026-08-22-bilingual-documentation-pairs.zh.md)（`specs/` 语料及其索引）；这些记录保持活跃并带上交叉链接。RFC 树、`cli/README`、负载测试 README、`AGENTS.md`/`CLAUDE.md` 以及 `dev-loop` 与 `iterating` skill 的入链迁到扁平路径。

## Alternatives considered

- **保留 `specs/` 原地重写。** 落选：层级定义仍有两份，手工索引仍无门禁检查，`specs/` 仍在换行与链接语料之外。
- **把参考页放到 `docs/subsystems/` 下。** 落选：索引与每页之间多出一层目录；扁平布局让每张参考页都与索引和运维指南并肩。
- **把 `PRINCIPLES.md` 与 `KNOWN_ISSUES.md` 保留为归档与账本。** 落选：那些规则是当前权威，应住在 `core-guidelines.md`；开放限制应住在拥有该管线的页面；归档叙述的是语料禁止的历史。

## Consequences

换来：一套层级定义与一份索引；`docs/**` 进入换行与链接门禁；每页陈述当前事实，42 篇文档带预算。

代价：34 个 spec 对与 2 个根文件退役，所有入链修复一次，`specs/` 路径消失。`hdsh adopt` 管理的 `docs/i18n/` 文件保持采纳字节，因为 `hdsh adopt verify` 钉住它们。

验证：`hdsh pairing verify`、`hdsh docs wrap`、`hdsh docs links`、`hdsh docs budgets`（42 篇文档）、`hdsh rfc verify`、`hdsh rfc archive` 与 `hdsh adopt verify` 通过；修复 `metricsdoc` 模板后 `go generate ./...` 无漂移，`golangci-lint run ./tools/metricsdoc/...` 干净。
