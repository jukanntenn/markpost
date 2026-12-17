# RFC: 单一 Caddyfile 路由核心与部署配置的漂移门禁

Status: implemented

[English](2026-12-13-caddyfile-core-and-config-drift-gates.md) | 中文

## Problem

同一套运行拓扑——Caddy 加 Go 后端容器，旁边经 Unix socket 相连的 Postgres 兄弟容器——由多份面向不同受众的配置文件描述，而它们共享的内容全部以复制而非引用的方式存在。

五份 Caddyfile 各自携带同一段约 40 行的路由核心：镜像默认文件、其 TLS 变体（由 e2e、本地验收与压测挂载），以及三份部署模板——其中两份只差一行注释，第三份把 reverse_proxy 块重复了五次。compose 家族以同样的方式重复：六份文件中的四份各自携带同一组五个 Postgres GUC 调优参数——值一致、次序不一致——日志轮转上限与 socket 健康检查也以复制粘贴的方式复现。

副本在承诺一致的地方并不一致。每份部署用的 Caddyfile 都设置 `X-Content-Type-Options` 与 `Referrer-Policy` 响应头；镜像默认文件及其 TLS 变体没有设置，因此 e2e、本地验收与压测运行的是一个缺少生产响应头的边缘。TLS 变体中的一条注释指向不存在的模板路径。没有任何检查在比较这个家族：prek 校验每份 compose 文件可解析、每份部署模板可渲染，但没有门禁断言"描述同一形状的文件保持等价"。对共享行为的任何修改——新增代理路径、调整缓存策略、重新调优 GUC——意味着最多六份文件的手工复制，没有任何机制保证副本一致。

## Decision

两个家族按各自实际共享的内容，采用两个不同的答案。

**Caddyfile：单一核心，引用使用。** Caddyfile 片段（snippet）——命名定义一次、按名导入、支持位置参数的块——是 Caddy 内建的共享机制。`docker/caddy/core` 以片段形式承载全部共享定义：`backend`，普通 reverse_proxy；`backend_xff`，host 网关之后使用的 XFF 变体；`markpost_static_files` 及其两个 handler `markpost_static` 与 `markpost_static_cdn`；以及 `markpost_site`，即整个站点——`X-Content-Type-Options` 与 `Referrer-Policy` 响应头、压缩、五条路由 handle（`/api/v1/*`、`/static/*`、`/swagger/*`、`/mpk-*`、`/p-*`）、静态 handler、品牌化的 404 页面与日志。核心只引用容器内路径（`127.0.0.1:7330`、`/app/frontend`），因此在每个环境完全相同。`docker/Dockerfile` 把它烤到 `/etc/caddy/core`，与默认 Caddyfile 并列——在[单一多架构镜像](2026-06-06-single-multi-arch-image-with-caddy.zh.md)上新增一行 COPY。

其余每份 Caddyfile 都是薄 wrapper，只含全局选项、`import core` 与一个按片段参数选择行为的站点块：纯 HTTP 用 `import markpost_site backend markpost_static`，生产用 `import markpost_site backend_xff markpost_static_cdn`，其 Jinja wrapper 插值回环发布的端口。站点块在 import 之外可持有 `tls`；TLS 变体 `docker/Caddyfile.local` 用它承载 `tls internal`。`import core` 相对引用文件解析，因此挂载到 `/etc/caddy/Caddyfile` 的 wrapper 原样使用烤入的核心：部署仍把它的 Caddyfile 挂载在这一路径上，运行拓扑不受影响——生产 TLS 仍按[共享网关设计](2026-08-23-origin-port-443-shared-gateway.zh.md)留在 host 网关。dev 与 staging 部署同一份 wrapper `Caddyfile.plain`，它与镜像默认文件携带相同的 `auto_https off` 全局选项——两份文件只有在全局选项一致时 adapt 结果才一致。安全响应头位于 `markpost_site`，因此镜像默认、e2e、本地验收与所有部署环境提供相同的响应头。

**compose：保留分叉，锁定形状。** compose 家族的差异是按受众刻意设计的——自包含的 quickstart、无持久数据的验收栈、放宽限流的 e2e 栈、资源受限的压测栈——因此共享部分不做抽取，改为断言。`scripts/check_compose_shape.py` 从事实的属主文件读取标准：它渲染部署 compose 模板的生产场景，并断言其余每份 compose 文件在五个 GUC 的集合与取值（调优依据见 [Postgres 调优](../../../../specs/backend/postgres-tuning.zh.md)）、`postgres:17-alpine` 钉版、每个非常驻服务的日志轮转上限，以及凡使用 socket 卷处通过共享 socket 的 `pg_isready` 健康检查上保持一致。重新调优只改模板，检查自动跟随、无需改动。`scripts/check_compose_shape_test.py` 钉住被检结构——GUC 名与取值、钉版、上限、健康检查——模板改动无法悄然缩小检查覆盖面。刻意不同的文件按检查项登记在脚本的 `EXEMPT` 中：quickstart 的 `docker/docker-compose.yml` 与 `e2e/docker-compose.yml`，二者使用镜像默认的 Postgres 调优；e2e 栈同时不设日志上限，因为它每次运行后即被拆除。这份登记就是有意分歧的清单，条目所指的文件消失时门禁失败。

**部署时门禁与审计。** `devops/ansible/deploy.yml` 在每份渲染产物替换线上文件之前校验它，此时没有任何容器停止。compose 模板任务执行 `validate: docker compose -f %s config -q`。Caddyfile 模板任务把镜像拉取排在自身之前，用钉版镜像里的 caddy 校验自己的渲染产物——`docker run --rm -v %s:/etc/caddy/Caddyfile.check --entrypoint caddy {{ image }} validate --config /etc/caddy/Caddyfile.check --adapter caddyfile`——渲染文件暂存于 `/etc/caddy` 之内，`import core` 对烤入的核心解析。生产 host 网关站点块由 host 自己的 caddy 校验——`caddy validate --config %s --adapter caddyfile`——即网关运行的那个二进制。校验失败即任务失败，该任务的目标文件不被改动。钉版镜像是每台部署主机都有的校验器（dev 与 staging 主机的容器之外没有 caddy），评判文件的二进制就是将要服务它的二进制。`ansible-playbook devops/ansible/deploy.yml --check --diff` 把每份模板对着线上文件渲染，任何带外改动以 diff 形式报告；check 模式不写任何文件，也不运行校验。

## Gate inventory

所有门禁都是根 `prek.toml` 中的 prek 钩子，因此 CI lint 任务的单一 `prek run --all-files` 步骤全部执行。它们同时属于 `lint` 组，因此 Stop 钩子的 `prek run --group lint --all-files` 会在每个 agent 回合结束时执行它们（[记录](../../proposed/process/2026-12-18-ansible-deployment-gates.zh.md)）。每个调用 caddy 的门禁都用官方 `caddy` 镜像运行它，tag 与 `docker/Dockerfile` 的 `CADDY_VERSION` 一致——即仓库发布的 caddy 版本——因此任何机器都无需安装 caddy 二进制，负责格式化、校验与 adapt 的二进制与镜像携带的完全相同。docker 缺席时门禁带提示跳过；CI 环境下（`CI` 环境变量）同样的缺席使运行失败，工具缺失只可能让本地运行跳过，不可能让 CI 静默失守。CI workflow 无需任何改动：钩子自行拉取所用镜像。渲染 Jinja 的门禁经 `scripts/with_render_libs.py` 启动：解释器自带 jinja2 与 PyYAML 时直接使用，否则经 `uvx --with "jinja2>=3.1,<4" --with "pyyaml>=6,<7"` 重跑，因此 runner 无需依赖其系统 Python，也没有门禁会因缺库而跳过。

- **Caddyfile 格式**——`scripts/check_caddyfiles.py fmt`（钩子 `caddy-fmt`）对每个名为 `Caddyfile*` 的文件与 `docker/caddy/` 下的全部内容运行 `caddy fmt --overwrite`：就地改写，改动了文件即以 1 退出。发现方式是文件名约定，新 wrapper 在命名匹配的那一刻起就在门禁之内。Jinja wrapper 豁免：格式化工具会把 Jinja 标签重排为渲染错误的输出。
- **Caddyfile 有效性**——`caddy-validate` 对每个 wrapper 运行 `caddy validate --adapter caddyfile`，各在核心旁暂存以使 import 可解析，并对 Jinja wrapper 的每一份不同渲染结果执行同样的校验。validate 离线完成 adapt 与 provision：容器无网络，宿主路径为只读挂载。host 网关站点块在此只做 adapt，因为它的证书是 host 上的文件；部署时由 host caddy 完整校验。
- **wrapper 纯度**——"核心之外无路由"这条规则有自己的门禁 `caddy-purity`。对每份具体 wrapper 与渲染后的 Jinja wrapper 做语法检查，只允许全局选项、`import core` 与一个仅含 `import` 和 `tls` 的站点块。对 `docker/`、`devops/`、`scripts/`、`e2e/` 下能承载 Caddyfile 语法的文件——名为 `Caddyfile*` 的文件、`docker/caddy/`、`*.caddy`、部署用的 `*.j2` 模板与 Dockerfile——做扫描，在核心与 host 网关站点块之外出现路由指令时失败。wrapper 里长出的游离 `reverse_proxy` 在提交时即失败。
- **Caddyfile 等价性**——`caddy-equivalence` 要求描述同一站点的 `docker/Caddyfile` 与 `Caddyfile.plain` adapt 出逐字节一致的 JSON。adapt 输出是确定性的——注释、import、片段全部解析，键在每次运行中次序相同——且两份文件在各自的运行中从同一容器路径 adapt，因为输出在 file server 的 hide 列表中嵌入配置文件路径。不存任何基准：升级 caddy 带来的渲染变化对两侧同样生效，除非两份文件真的分岔，门禁保持绿色。
- **compose 解析**——`compose-config` 对五份静态 compose 文件（dev 栈、quickstart、验收、e2e 与压测）运行 `docker compose config -q`；`ansible-templates` 把每份渲染出的部署 compose 送入同一条命令。
- **compose 形状**——`compose-shape`，即 Decision 中的形状检查，其单元测试套件在独立的钩子 `compose-shape-tests` 上。

`scripts/check_caddyfiles_test.py` 在钩子 `caddyfiles-tests` 上覆盖无需 caddy 的判定逻辑——wrapper 语法、路由扫描与版本钉定。

## Alternatives considered

**compose `include`/`extends` 统一。** quickstart compose 是面向用户的工件，契约就是独立成立；跨文件引用会破坏它。验收、e2e、压测各自经显式 `-f` 路径起栈，还要把被引用文件一并携带。`extends` 不导入卷，且序列按追加合并，与家族的刻意差异冲突（验收栈不保有数据卷；e2e 使用镜像默认调优；压测钉住资源上限）。部署模板已经用 Jinja 条件参数化了生产形状，再加一层参数化只会增加规则而不会减少副本。分叉刻意存在的地方，诚实的机制是断言共享形状，而不是消灭分叉。

**为 Caddyfile 家族做带投影的生成器。** 用单一源文件渲染出每份 Caddyfile。Caddy 在解析期就完成共享定义的解析，投影步骤毫无收益；生成产物恰好重新引入要消除的故障——副本相对源漂移——而生成文件禁止手改的规则会封死运维现用的热修复路径。

**用 `{$ENV}` 变量参数化的单一 Caddyfile。** Caddyfile 环境占位符从执行 adapt 的进程环境解析，未设置时展开为空字符串，接线错误会变成静默损坏的站点而不是响亮的失败。且家族的分叉是结构性的——TLS、站点地址、XFF 处理——不只是取值。

**Caddyfile 家族也只加门禁、保留副本。** 门禁在漂移发生后才能发现；导入共享核心让漂移无法发生。路由核心承载安全响应头与缓存策略——副本之间的静默分歧是缺陷，不是风格问题。

**在烤入核心旁挂载一份活的核心。** 容器将为每项共享定义携带两份副本，其相等性需要一个断言——等于把"副本加门禁"的设计搬进单个容器。它买到不经镜像构建的热修复，代价是每项共享定义重新变回需要相等性门禁的副本。

**为部署时校验在主机上安装 caddy。** dev 与 staging 部署主机的容器之外没有 caddy，这为每台主机增加一个依赖，去回答钉版镜像用将要服务该文件的二进制就能回答的问题。

**为等价门禁存储 adapt 基准。** 拿文件与保存的快照比较，会让每次 caddy 升级都变红，门禁在设计上就版本敏感。同一二进制下对两份文件的活比较不需要基准，升级后除非真的分岔否则保持绿色。

## Consequences

对共享路由的一次修改——新增代理路径、缓存策略、GUC 取值——只落在一个文件，`docker/caddy/core` 或部署 compose 模板，各门禁点名每一份必须跟随的副本。e2e、本地验收与压测运行的是生产所服务的同一组安全响应头，容量压测栈携带生产的日志上限。

共享路由随镜像发布。只改 Caddyfile 的边缘热修复需要一次镜像构建，而 wrapper 只能在烤有它所导入核心的镜像上运行。部署时的 Caddyfile 校验正是让这种耦合安全的东西：wrapper 部署到没有核心的钉版镜像上时校验失败，报 `File to import not found: core`，线上文件保持原位。quick start 不在这道护栏之内——它从 `main` 下载 `docker/Caddyfile` 并挂到 `jukanntenn/markpost:latest` 容器上，于是只要 `main` 的 wrapper 领先于镜像，容器的 Caddy 就在启动时以同一错误失败。

格式与有效性门禁按文件名约定发现 Caddyfile；纯度扫描只认识 Caddy 2.9 已定义的路由指令，以及按约定承载 Caddyfile 语法的文件。约定之外命名的文件，或未来版本引入的指令，在清单收录之前对门禁不可见。形状门禁断言的是与生产渲染一致，不是调优本身的最优性：一个在全家族一致错误的值可以通过，调优判断仍由 [Postgres 调优](../../../../specs/backend/postgres-tuning.zh.md)规范承载。check 模式不运行校验，因此 `--check --diff` 报告漂移，但对渲染产物能否被接受不作任何承诺。

## Verification

- 注入的漂移经真实钩子失败：未格式化的 wrapper 挡在 `caddy-fmt`；损坏的 import 挡在 `caddy-validate`；对 `docker/Caddyfile` 或 `Caddyfile.plain` 的单边改动挡在 `caddy-equivalence` 并给出 diff；wrapper 里或被扫描文件中任何其他位置的路由指令挡在 `caddy-purity`；一个字符的 GUC 改动、另一个镜像 tag、放宽的日志上限或缺少 socket 标志的健康检查各自挡在 `compose-shape`；被引擎拒绝的渲染 compose 挡在 `ansible-templates`。docker 缺席时，每个门禁在本地运行中跳过，在 `CI` 下失败。
- `Caddyfile.plain` 与生产 wrapper adapt 出的 JSON 与它们所替代的部署模板相同，唯一差异是 file server 的 hide 列表指向 `/etc/caddy/core` 而非 wrapper。相对各自的前身，`docker/Caddyfile` 与 `docker/Caddyfile.local` 增加了安全响应头，`docker/Caddyfile` 还增加了 `auto_https off` 全局选项。由镜像构建的本地验收栈对 `/api/v1/health`、一个静态页与一个 404 的响应都带这两个响应头。
- 部署时任务通过把 `deploy.yml` 自身的 `validate` 命令对着预置的目标文件渲染来验证：损坏的 compose、钉版镜像无法校验的 wrapper、没有烤入核心的镜像，以及被宿主 caddy 拒绝的网关站点块，各自使对应任务失败且该任务的目标文件逐字节不变；check 模式下每个目标文件都不被触碰。
