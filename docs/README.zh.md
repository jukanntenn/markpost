# markpost 文档

[English](README.md) | 中文

每行一篇文档及其拥有的事实；改动哪个主题，就读拥有该主题的页面。文档规则见 [AGENTS.md](AGENTS.md)。

## 参考页

| 页面                                              | 拥有的事实                                            |
| ------------------------------------------------- | ----------------------------------------------------- |
| [architecture.md](architecture.zh.md)             | 有序地图：组件、边界、新行为的落点                    |
| [core-guidelines.md](core-guidelines.zh.md)       | 编写代码的行为与编码规则                              |
| [development.md](development.zh.md)               | 贡献者环境、日常工作流、CI 摘要                       |
| [testing.md](testing.zh.md)                       | 测试层级与测试写法、运行方式                          |
| [api.md](api.zh.md)                               | REST API 设计规则与非显然的响应契约                   |
| [auth.md](auth.zh.md)                             | JWT、refresh 轮换、OAuth、密码登录、会话、Post Key    |
| [oidc.md](oidc.zh.md)                             | OpenID Connect 登录：提供商配置、令牌校验、账号映射   |
| [caching.md](caching.zh.md)                       | 读路径缓存层、ETag、渲染缓存、HTTP 头、压缩           |
| [cli.md](cli.zh.md)                               | 独立 `markpost` 客户端                                |
| [cloudflare.md](cloudflare.zh.md)                 | 部署模式、CDN 缓存与清除契约、客户端 IP 传递          |
| [configuration.md](configuration.zh.md)           | 配置加载、环境变量映射、校验                          |
| [database.md](database.zh.md)                     | 数据表、模式约定、DSN、PostgreSQL 调优                |
| [delivery.md](delivery.zh.md)                     | 投递队列、调度器、重试与退避、崩溃恢复                |
| [docker.md](docker.zh.md)                         | 生产镜像构建                                          |
| [email-posts.md](email-posts.zh.md)               | 邮件摄取、渲染、沙箱页面、飞书卡片                    |
| [errors.md](errors.zh.md)                         | 分层错误契约、`apierr`、请求校验                      |
| [frontend.md](frontend.zh.md)                     | 静态导出、路由与守卫、状态、构建                      |
| [keyword-filter.md](keyword-filter.zh.md)         | 渠道关键词过滤语法与匹配                              |
| [localization.md](localization.zh.md)             | 后端消息包与前端语言区域                              |
| [markdown-rendering.md](markdown-rendering.zh.md) | goldmark 管线、清洗、帖子页面外壳、CJK 强调、已知限制 |
| [mcp-server.md](mcp-server.zh.md)                 | `markpost-mcp` 服务端设计                             |
| [observability.md](observability.zh.md)           | 日志、链路、指标装配                                  |
| [rate-limiting.md](rate-limiting.zh.md)           | 限流器、键维度、豁免、响应头                          |

## 运维与指南

| 页面                                                           | 拥有的事实                                 |
| -------------------------------------------------------------- | ------------------------------------------ |
| [deployment.md](deployment.zh.md)                              | 环境、Ansible playbook、运维任务、镜像 tag |
| [deployment-cloudflare.md](deployment-cloudflare.zh.md)        | 生产 Cloudflare 接入、密钥、部署与验证     |
| [backup.md](backup.zh.md)                                      | pgBackRest WAL 归档、恢复手册、恢复姿态    |
| [monitoring.md](monitoring.zh.md)                              | 监控项、通知渠道、告警归属、心跳、定时任务 |
| [email-notifications.md](email-notifications.zh.md)            | 将 mailrise 收件人路由到 markpost          |
| [agent-loop-runbook.md](agent-loop-runbook.zh.md)              | 代理驱动开发循环的激活与平台约束           |
| [mcp.md](mcp.zh.md)                                            | 安装与配置 `markpost-mcp`                  |
| [metrics.md](metrics.zh.md)                                    | 生成的指标清单                             |
| [cookbook/](cookbook/responding-to-pr-review-on-a-stack.zh.md) | 带验证步骤的实操手册                       |
| [i18n/](i18n/README.zh.md)                                     | 双语配对契约与翻译规则                     |
