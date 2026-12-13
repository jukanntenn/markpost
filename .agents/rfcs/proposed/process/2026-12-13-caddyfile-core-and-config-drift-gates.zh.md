# RFC: 单一 Caddyfile 路由核心与部署配置的漂移门禁

Status: proposed

[English](2026-12-13-caddyfile-core-and-config-drift-gates.md) | 中文

## Problem

同一套运行拓扑——Caddy 加 Go 后端容器，旁边经 Unix socket 相连的 Postgres 兄弟容器——由多份面向不同受众的配置文件描述，而它们共享的内容全部以复制而非引用的方式存在。

五份 Caddyfile 各自携带同一段约 40 行的路由核心：镜像默认的 `docker/Caddyfile`、其 TLS 变体 `docker/Caddyfile.local`（由 e2e、本地验收与压测挂载），以及部署模板 `devops/ansible/templates/Caddyfile.dev`、`Caddyfile.staging`、`Caddyfile.production.j2`。dev 与 staging 模板只差一行注释；production 模板把 reverse_proxy 块重复了五次。compose 家族以同样的方式重复：六份文件中的四份（`devops/ansible/templates/docker-compose.yml.j2`、`devops/docker-compose.yml`、`docker/docker-compose.local.yml`、`scripts/loadtest/capacity/docker-compose.yml`）各自携带同一组五个 Postgres GUC 调优参数——值一致、次序不一致——日志轮转上限与 socket 健康检查也以同样的复制粘贴方式复现。

副本在承诺一致的地方并不一致。每份部署用的 Caddyfile 都设置 `X-Content-Type-Options` 与 `Referrer-Policy` 响应头，镜像默认文件及其 TLS 变体没有设置，因此 e2e、本地验收与压测运行的是一个缺少生产响应头的边缘。`docker/Caddyfile.local` 中的一条注释指向不存在的模板路径。没有任何检查在比较这个家族：prek 校验每份 compose 文件可解析、每份部署模板可渲染，但没有门禁断言"描述同一形状的文件保持等价"。对共享行为的任何修改——新增代理路径、调整缓存策略、重新调优 GUC——意味着最多六份文件的手工复制，没有任何机制保证副本一致。

## Proposal

两个家族按各自实际共享的内容，采用两个不同的答案。

**Caddyfile：单一核心，引用使用。** Caddyfile 片段（snippet）——命名定义一次、按名导入、支持位置参数的块——是 Caddy 内建的共享机制。新文件 `docker/caddy/core` 以片段形式承载全部共享定义：普通 reverse_proxy、host 网关之后使用的 XFF 变体、五条路由 handle（`/api/v1/*`、`/static/*`、`/swagger/*`、`/mpk-*`、`/p-*`）、带缓存策略的静态文件服务、品牌化的 404 页面与日志配置。核心只引用容器内路径（`127.0.0.1:7330`、`/app/frontend`），因此在每个环境完全相同。`docker/Dockerfile` 把它烤到 `/etc/caddy/core`——在[单一多架构镜像](../../implemented/process/2026-06-06-single-multi-arch-image-with-caddy.zh.md)上新增一行 COPY。

每份具体 Caddyfile 收敛为薄 wrapper：全局选项、`import core`、一个按片段参数选择行为的站点块——纯 HTTP 用 `import markpost_site backend markpost_static`，生产用 `import markpost_site backend_xff markpost_static_cdn`，其 Jinja wrapper 插值回环发布的端口。`import core` 相对引用文件解析，因此挂载到 `/etc/caddy/Caddyfile` 的 wrapper 原样使用烤入的核心：ansible 的挂载点、compose 卷清单、playbook 任务都不变，运行拓扑不受影响——生产 TLS 仍按[共享网关设计](../../implemented/process/2026-08-23-origin-port-443-shared-gateway.zh.md)留在 host 网关。dev 与 staging 模板合并为单一 `Caddyfile.plain`。安全响应头移入共享片段，镜像默认、e2e、验收与所有部署环境由此提供相同的响应头。

**compose：保留分叉，锁定形状。** compose 家族的差异是按受众刻意设计的——自包含的 quickstart、无持久数据的验收栈、放宽限流的 e2e 栈、资源受限的压测栈——因此共享部分不做抽取，改为断言。新的检查在承诺生产形状的文件上强制：同一组五个 GUC 及其值（调优依据见 [Postgres 调优](../../../../specs/backend/postgres-tuning.zh.md)）、同一 `postgres:17-alpine` 钉版、同一日志轮转上限，以及凡使用 socket 卷处通过共享 socket 的 `pg_isready` 健康检查。刻意不同的文件——quickstart 的 `docker/docker-compose.yml` 与 `e2e/docker-compose.yml`，二者使用镜像默认的 Postgres 调优——按名登记为豁免；豁免清单就是有意分歧的记录。

**部署时门禁与审计。** compose 模板任务增加 `validate: docker compose -f %s config -q`，生产 host 网关站点块增加 `caddy validate --config %s --adapter caddyfile`。二者都在目标主机上针对渲染产物、在替换线上文件之前运行；校验失败即任务失败，目标文件不被改动。容器 Caddyfile 不设 ansible 侧校验器——部署主机的容器之外没有 caddy 二进制，容器启动加 compose `wait: true` 就是那里的门禁。`ansible-playbook devops/ansible/deploy.yml --check --diff` 把每份模板对着线上文件渲染，任何带外改动以 diff 形式报告。

范围还包括：`docker/Caddyfile.local` 的陈旧注释、部署文档指向验收 compose 与 TLS 表的引用，以及 `scripts/docker/Caddyfile.local/` 空目录——bind 挂载源缺失时 Docker 创建的残留物。

## Gate inventory

所有门禁都是根 `prek.toml` 中的 prek 钩子，因此 CI lint 任务的单一 `prek run --all-files` 步骤全部执行。

- **Caddyfile 格式**——不带 flag 的 `caddy fmt` 在输入未格式化时以 1 退出（Caddy ≥ 2.6.3；镜像钉 2.9.1），它本身就是检查；现有钩子保留 `--overwrite` 作为修复器。门禁逐一手写枚举核心与全部 wrapper。Jinja wrapper 豁免：格式化工具会把 Jinja 标签重排为渲染错误的输出。
- **Caddyfile 有效性**——每个 wrapper 在核心旁的暂存目录跑 `caddy validate --adapter caddyfile`，使 import 可解析。validate 离线完成 adapt 与 provision，不绑定监听器、不访问网络。
- **Caddyfile 等价性**——`docker/Caddyfile` 与渲染后的 `Caddyfile.plain` 描述同一站点，二者的 `caddy adapt` JSON 必须逐字节一致。adapt 输出是确定性的——注释、import、片段全部解析，键已排序——且两个变体以同名文件 adapt，因为输出在 file server 的 hide 列表中嵌入了源文件路径。
- **compose 解析**——现有 `docker compose config -q` 钩子扩展到 `e2e/docker-compose.yml` 与压测栈；Jinja 渲染场景额外把每份渲染出的 compose 送入 `docker compose config -q`。
- **compose 形状**——上述新检查，附单元测试，沿用现有 `scripts/check-ansible-templates.py` 及其测试的模式。

## Alternatives considered

**compose `include`/`extends` 统一。** quickstart compose 是面向用户的工件，契约就是独立成立；跨文件引用会破坏它。验收、e2e、压测各自经显式 `-f` 路径起栈，还要把被引用文件一并携带。`extends` 不导入卷，且序列按追加合并，与家族的刻意差异冲突（验收栈不保有数据卷；e2e 使用镜像默认调优；压测钉住资源上限）。部署模板已经用 Jinja 条件参数化了生产形状，再加一层参数化只会增加规则而不会减少副本。分叉刻意存在的地方，诚实的机制是断言共享形状，而不是消灭分叉。

**为 Caddyfile 家族做带投影的生成器。** 用单一源文件渲染出每份 Caddyfile。Caddy 在解析期就完成共享定义的解析，投影步骤毫无收益；生成产物恰好重新引入要消除的故障——副本相对源漂移——而生成文件禁止手改的规则会封死运维现用的热修复路径。

**用 `{$ENV}` 变量参数化的单一 Caddyfile。** Caddyfile 环境占位符从执行 adapt 的进程环境解析，未设置时展开为空字符串，接线错误会变成静默损坏的站点而不是响亮的失败。且家族的分叉是结构性的——TLS、站点地址、XFF 处理——不只是取值。

**Caddyfile 家族也只加门禁、保留副本。** 门禁在漂移发生后才能发现；导入共享核心让漂移无法发生。路由核心承载安全响应头与缓存策略——副本之间的静默分歧是缺陷，不是风格问题。

## Acceptance criteria

- `docker/caddy/core` 之外不存在任何路由指令；每份具体 Caddyfile 都是只含全局选项、`import core` 与一个站点块的 wrapper。
- 对共享路由行为的一次修改——新增代理路径——只落在 `docker/caddy/core`，即达镜像默认、e2e、本地验收与全部三个部署环境。
- 本地验收栈的响应与生产携带相同的安全响应头。
- 注入的漂移在本地与 CI 响亮失败：未格式化的 wrapper 挡在格式门禁；损坏的 import 挡在 validate；移除响应头片段挡在等价门禁；任一 compose 文件中一个字符的 GUC 改动挡在形状门禁。
- 六份 compose 文件全部通过 `docker compose config -q`，每份渲染出的部署场景同样通过。
- 蓄意损坏的 compose 模板使 playbook 的 validate 任务失败，且目标文件保持不变。
- 部署文件集合与运行拓扑不变：同样的远端路径、同样的端口、同样的 TLS 位置。

## Risks

- 共享路由随镜像发布：今天只需改 Caddyfile 的边缘热修复从此需要构建镜像。生产的钉版镜像必须与需要新片段的 wrapper 在同一变更中前进，否则部署在容器启动时失败——compose `wait: true` 会在部署轮内捕获，但晚于推送前的门禁。
- 仓库侧门禁看到的是仓库的核心；看不到已部署 wrapper 与更旧钉版镜像竞速的情况。该残余窗口被接受：它让部署响亮失败，其影响范围与今天挂载损坏 Caddyfile 的失败相同。
- `caddy fmt` 是词法工具且一次处理一个文件，门禁的文件清单必须随未来每个 wrapper 增补；未列入清单的 wrapper 会逃过格式门禁。
- 等价门禁依赖 `caddy adapt` 输出跨版本保持确定性。Caddy 升级可能因有意的渲染变化让门禁变红；应对是在新版本下重新基准化，这让门禁在设计上就是版本敏感的。
- 形状门禁把今天的生产调优定为标准，因此合法的重新调优也要改动门禁——每次调优多触一个文件，为响亮信号所接受。
- CI 增加 caddy 安装步骤（workflow 变更，ask-first）。caddy 缺席时门禁优雅跳过，因此安装被移除会让 CI 退化为不设防，而不是硬失败。
