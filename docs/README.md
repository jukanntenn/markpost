# markpost documentation

English | [中文](README.zh.md)

One row per document and the facts it owns; read the page owning the subject you are changing. The documentation rules live in [AGENTS.md](AGENTS.md).

## Reference pages

| Page                                           | Owns                                                                              |
| ---------------------------------------------- | --------------------------------------------------------------------------------- |
| [architecture.md](architecture.md)             | Ordered map: components, boundaries, where new behavior goes                      |
| [core-guidelines.md](core-guidelines.md)       | Behavioral and coding rules for writing code                                      |
| [development.md](development.md)               | Contributor setup, daily workflow, CI summary                                     |
| [testing.md](testing.md)                       | Test tiers and how to write and run tests                                         |
| [api.md](api.md)                               | REST API design rules and non-obvious response contracts                          |
| [auth.md](auth.md)                             | JWT, refresh rotation, OAuth, password login, sessions, Post Key                  |
| [oidc.md](oidc.md)                             | OpenID Connect sign-in: provider setup, token checks, account mapping             |
| [caching.md](caching.md)                       | Read-path cache layers, ETag, render cache, HTTP headers, compression             |
| [cli.md](cli.md)                               | The standalone `markpost` client                                                  |
| [cloudflare.md](cloudflare.md)                 | Deployment modes, CDN cache and purge contract, client IP relay                   |
| [configuration.md](configuration.md)           | Config loading, environment mapping, validation                                   |
| [database.md](database.md)                     | Tables, schema conventions, DSN, PostgreSQL tuning                                |
| [delivery.md](delivery.md)                     | Delivery queue, scheduler, retry and backoff, crash recovery                      |
| [docker.md](docker.md)                         | Production image build                                                            |
| [email-posts.md](email-posts.md)               | Email ingestion, rendering, sandboxed page, Feishu card                           |
| [errors.md](errors.md)                         | Layered error contract, `apierr`, request validation                              |
| [frontend.md](frontend.md)                     | Static export, routes and guards, state, build                                    |
| [keyword-filter.md](keyword-filter.md)         | Channel keyword filter grammar and matching                                       |
| [localization.md](localization.md)             | Backend message bundles and frontend locales                                      |
| [markdown-rendering.md](markdown-rendering.md) | Goldmark pipeline, sanitization, post page shell, CJK emphasis, known limitations |
| [mcp-server.md](mcp-server.md)                 | The `markpost-mcp` server design                                                  |
| [observability.md](observability.md)           | Logs, traces, metrics wiring                                                      |
| [rate-limiting.md](rate-limiting.md)           | Rate limiters, keys, exemptions, headers                                          |

## Operations and guides

| Page                                                        | Owns                                                                        |
| ----------------------------------------------------------- | --------------------------------------------------------------------------- |
| [deployment.md](deployment.md)                              | Environments, Ansible playbook, operational tasks, image tags               |
| [deployment-cloudflare.md](deployment-cloudflare.md)        | Production Cloudflare onboarding, secrets, deploy and verify                |
| [backup.md](backup.md)                                      | pgBackRest WAL archival, restore runbook, recovery posture                  |
| [monitoring.md](monitoring.md)                              | Monitors, notification channels, alert ownership, heartbeat, scheduled jobs |
| [email-notifications.md](email-notifications.md)            | Routing mailrise recipients to markpost                                     |
| [agent-loop-runbook.md](agent-loop-runbook.md)              | Agent-driven development loop activation and platform constraints           |
| [mcp.md](mcp.md)                                            | Installing and configuring `markpost-mcp`                                   |
| [metrics.md](metrics.md)                                    | Generated metric inventory                                                  |
| [cookbook/](cookbook/responding-to-pr-review-on-a-stack.md) | Step-by-step how-tos with verify steps                                      |
| [i18n/](i18n/README.md)                                     | Bilingual pairing contract and translation rules                            |
