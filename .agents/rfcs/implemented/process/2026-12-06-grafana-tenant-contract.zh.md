# RFC: markpost 的 Grafana 租户契约（面向线上平台）

Status: implemented

[English](2026-12-06-grafana-tenant-contract.md) | 中文

被 [markpost 的单一 Grafana 看板](2026-12-28-one-grafana-dashboard.zh.md) 部分取代，即本记录关于看板的决定。该契约的其余部分保留，两条记录交叉链接。

## 问题

hs1 上的 Grafana 是全体租户共用的一个实例（平台离开 NAS 时由 devops 仓库重建，存储为空、API 密钥重新签发），其 provisioning 目录下的文件是租户与它交互的唯一接口。Grafana 按名称顺序读取该目录，遇到第一个无效文件即停止；启动时 provisioning 出错会让进程退出，因此一个租户的失误会夺走所有租户的告警（`pkg/services/provisioning/provisioning.go:147-150`）。本仓库没有任何步骤在宣布文件完成之前让它们在 Grafana 上运行过。2026-10-11 的一版租户文件集重建曾记录为已实现，却从未到达 hs1：实例至今评估的是一套 2026-10-04 手写的、没有任何仓库追踪的配置。

在本地 Grafana 13.2.1 上与平台现有文件一起启动，那一版文件集会让进程无法启动：它的五个查询携带 `relativeTimeRange: {from: 0, to: 0}`，被 Grafana 拒绝（`pkg/services/ngalert/models/alert_query.go:69-72`）。它另有三处问题要到之后才显现：接触点复用了 receiver uid `markpost-email`，而平台的共享接触点文件已经定义了它，因此在空存储上启动会在第二次创建处退出（`pkg/services/provisioning/alerting/contact_point_provisioner.go:32-68`）；`policies` 条目被平台的 `policies.yaml` 取代，后者按名称排在后面并覆盖整棵策略树（`pkg/services/provisioning/alerting/notification_policy_provisioner.go:30-42`）；数据源 uid `victoriametrics` 与 `victorialogs` 在实例上不存在，实例的数据源是 `victoria-metrics`、`victoria-logs` 与 `jaeger`——provisioning 原样存储这些 uid，到评估时这样的规则以 `data source not found` 失败。

实例上那套配置的毛病是另一种：每条规则只按 `deployment.environment.name` 选择，而所有租户都带这个标签，其他租户的流量因此会触发 markpost 的告警。

## 决策

### 归属边界

本仓库只拥有 markpost 的告警规则与看板，此外在实例上一无所有。devops 仓库拥有实例与它共享出的一切：compose、数据源、SMTP，以及告警投递——一个服务实例上所有项目的接触点与一份通知策略。markpost 的文件因此永不携带 `contactPoints`、`policies`、`resetPolicies` 或规则级 `notification_settings`；告警发往何处不是本仓库说了算的事，结构检查会拒绝任何想说的文件。在共享路由上把 markpost 的告警与其他项目分开的是文件夹：每条规则都位于 `markpost` 文件夹，Grafana 以该文件夹（`grafana_folder`）标注其告警，平台的策略据此区分各个项目。实例自身的对象——文件夹、数据源、策略树——由 devops 仓库命名。

租户文件位于 `devops/ansible/files/grafana/provisioning/` 下，相对路径与它们在平台 provisioning 根目录下的路径一致：`alerting/markpost-rules.yaml`、`dashboards/markpost.yml` 与 `dashboards/markpost/`。看板与规则 uid 保持在 `markpost-*` 命名空间内、至多 40 个字符，删除后永不复用。

### 规则

十二条规则，四个组（`http`、`delivery`、`telemetry`、`logs`），每组每分钟评估一次，与[runbook](../../../../docs/monitoring.zh.md)的清单表对账：

| 规则                                              | 条件                                                                        | 持续 | 级别     |
| ------------------------------------------------- | --------------------------------------------------------------------------- | ---- | -------- |
| `markpost-http-5xx-warn`                          | 请求中 5xx 占比在 5m 内超过 5%                                              | 5m   | warning  |
| `markpost-http-5xx-crit`                          | 请求中 5xx 占比在 2m 内超过 20%                                             | 2m   | critical |
| `markpost-http-p95`                               | p95 请求时长超过 1s                                                         | 10m  | warning  |
| `markpost-http-rate-collapse`                     | 10m 请求速率低于一小时前取值的 20%                                          | 10m  | critical |
| `markpost-delivery-backlog`                       | `markpost.delivery.pending` 超过 100                                        | 10m  | warning  |
| `markpost-delivery-backlog-growth`                | 15m 内积压增长 50                                                           | 0m   | warning  |
| `markpost-delivery-failures`                      | `markpost.delivery.failed_total` 速率大于零，每个 `error_category` 一条告警 | 15m  | warning  |
| `markpost-cdn-purge-failures`                     | `markpost.cdn.purge_failure_total` 速率大于零（staging、production）        | 15m  | warning  |
| `markpost-telemetry-gap-{dev,staging,production}` | 10m 内没有 `go.goroutine.count` 样本                                        | 0m   | critical |
| `markpost-error-log-rate`                         | 每个服务 5m 内 ERROR 记录数超过 10                                          | 5m   | warning  |

规则对 dev、staging 与 production 一视同仁：相同的规则、相同的级别，没有哪个环境是另一个的彩排。每条查询都钉住 `service.name`——把 markpost 与其他租户分开的标签——只有 telemetry-gap 规则按环境切片，每个环境各一条，因为环境的静默是唯一只有该环境自己能报告的故障。一条规则只在某个环境没有对应信号时才离开该环境：CDN 清除失败规则选取 staging 与 production，因为 dev 没有 Cloudflare。runbook 的单行失败清单交付为两条规则，投递失败与 CDN 清除失败因此以独立阈值告警；telemetry-gap 规则携带 `env` 标签，因为 Alertmanager 格式的标签名装不下带点的 `deployment.environment.name`。`noDataState` 在每条规则上都是 OK：序列缺席意味着「没有流量」——或者管线本身断了，而后者正是 telemetry-gap 规则在其余规则保持安静时开火的情形；可用性本身归 kuma 管。telemetry-gap 规则键在服务端发出的运行时 gauge 上（见[断流规则的决定](../bug-fix/2026-12-25-telemetry-gap-rules-key-on-an-emitted-metric.zh.md)）；ERROR 日志速率规则以 `stats` 查询读取日志库并参与求值（见[日志查询的决定](../bug-fix/2026-12-26-logs-queries-carry-a-query-type-the-datasource-reads.zh.md)）。

### 规范文件形态

一条规则写明一个数据源查询（`refId` A）和一个 threshold 节点（`refId` B），并写 `condition: B`——ERROR 日志速率规则在两者之间有一个 reduce 节点（`A`、`B`、`C`；`condition: C`），因为 stats 帧是一个序列，而 threshold 读的是一个值。Grafana 会补全它要补全的字段——`orgId`、`intervalMs`、`maxDataPoints`、模型内部的诸项——但有两处约束不是默认值。每个查询都是即时查询：无论 `relativeTimeRange` 写了什么，Grafana 都在一个时间点上评估它，但每个范围的 `from` 不大于 `to` 时它拒绝整个文件（`pkg/services/ngalert/models/alert_query.go:69-72`），因此每个 `from` 只镜像该查询自己的回看窗口，不多不少。summary 做不了算术：Go 模板没有运算符，Grafana 会在每次评估时记录「Error in expanding template」而注解出来是空的——百分比因此放到查询里算，阈值也写成百分比。

两个状态要写明，因为它们的默认值不同：`noDataState` 在每条规则上都是 OK，默认值会在流量一停时就告警；`execErrState` 是 Alerting——默认值本身——写明是为了免得读者去查。每条规则写明自己的看板（`dashboardUid` 与 `panelId`，外加一条 `runbook` 注解）。telemetry-gap 规则键在 `go.goroutine.count` 上——服务端发出的运行时 gauge：对一个没人发送的名称做 `absent_over_time` 永远不会停止触发。打到日志数据源的查询点名其插件认识的类型之一——`instant`、`stats`、`statsRange`、`hits`——因为换成别的任何值，回来的是日志行。数据源 uid 是平台的三个：`victoria-metrics`、`victoria-logs`（插件 `victoriametrics-logs-datasource`）与 `jaeger`。

规则经 `deleteRules` 离开实例：provisioning 按 uid 增改、永不删除，因此一条从文件里拿掉的规则会一直运行，直到它的 uid 被列在那里。目前没有规则被列出：文件与实例持有同样的十二条。

### 看板

看板保留它已有的 uid，在 `markpost-*` 命名空间内；自[单一 Grafana 看板记录](2026-12-28-one-grafana-dashboard.zh.md)起只有一个看板，布局归该记录；每个查询读平台的数据源 uid、钉住 `service.name`，并按 `env` 变量过滤。这个钉住是承重的：存储是共享的，而 `progress` 带着它自己的 `deployment.environment.name` 取值，只按这个标签选择的选择器因此把 progress 的请求速率画成了 markpost 的——请求速率面板上 `production` 名下唯一的序列就是 progress 的。静态检查把每个看板查询都约束在这个钉住上，`env` 变量自己的那条也不例外。provider 设 `folder: markpost` 与 `updateIntervalSeconds: 30`：取值不大于 10 时 Grafana 改为监视文件系统而非轮询，而监视事件不保证能穿过 Docker bind mount。`allowUiUpdates` 为 false——文件是事实来源；不设 `folderUid`：文件夹的 uid 由重建后的实例分配。

### 推送与证明

[`grafana-tenant.yml`](../../../../devops/ansible/grafana-tenant.yml) 之所以是独立的 playbook，是因为观测平台与部署目标不同机，`deploy.yml` 只管应用主机。它不持有任何 Grafana 登录：没有 token、没有 vault 身份、没有 API 调用。在第一个字节到达 hs1 之前，它先在两处证明这些文件。第一，[`scripts/check_grafana_files.py`](../../../../scripts/check_grafana_files.py) 在仓库检出的位置静态检查目录树——在 `--check` 下也运行。第二，在 hs1 上，playbook 读取平台 Grafana 容器所运行的镜像，看不到它就拒绝继续，然后从该镜像在目录树的一份临时副本上启动一个一次性 Grafana——随机回环端口、一次性登录、平台自己的实例不受触碰，容器无论如何都会被移除。它必须恰好加载本仓库声明的一切。此后 play 才复制文件：一份明确列出、不点本项之外任何文件名的清单，一次 `dashboards/markpost` 的 `mkdir`——play 唯一创建的目录——世界可读的权限，不使用 `become`：hs1 上这棵目录树归登录用户所有。未变更的文件是零操作拷贝，重复运行不留残渣。

推送的文件如何生效归平台应用：看板在 provider 的 30 秒重扫内出现；告警规则在平台下次重载其 provisioning 时生效，大约再过那么久。play 既不强求也不验证二者，平台自己的日志会点名它拒收了什么。文件离开目录树与从 play 中移除其拷贝发生在同一变更里；规则经 `deleteRules` 中的 uid 离开。

### 结构检查

[`scripts/check_grafana_files.py`](../../../../scripts/check_grafana_files.py) 以两种模式运行。静态检查——默认，需要 PyYAML、不需要 Grafana——把目录树约束在：只含本项目的文件；只含 Grafana 13.2.1 的 schema 真正读取的键，因为 provisioning 解码器对未知键一声不吭地丢弃；provider 的约束（folder 与 name、不设 `folderUid`、轮询高于监视阈值、拒绝 UI 编辑、容器侧路径）；看板（uid 命名空间与长度、非空标题、`id: null`、每个数据源 uid 对照平台的三个解析）；查询本身，规则与看板一视同仁——每条查询点名的指标拿到服务端清单里对照、钉住 `service.name`、日志查询取其插件认识的类型；规则（无投递键、uid 命名空间、Grafana 插值处无不转义的 `$`、无保留的 `grafana_` 标签前缀、summary 模板无算术、每个数据源查询 `from` 大于 `to`、`condition` 指向规则携带的查询、看板与面板引用解析进目录树、`deleteRules` 不出命名空间）。[`check_grafana_files_test.py`](../../../../scripts/check_grafana_files_test.py) 为每种缺陷搭一棵小树，要求检查恰好点名该缺陷，并检查仓库自己的树；prek 在检查器与目录树上运行它，CI 亦然。`--smoke --image` 是 playbook 在 hs1 上运行的证明。

## 验证

单元套件对其种下的每种缺陷逐个失败且点名精确，在提交的目录树上通过；prek 在检查器或目录树变更时运行它，CI 对两者运行。冒烟在目录树上启动的平台镜像 Grafana 13.4.0 恰好把四个看板与十二条规则加载进 `markpost` 文件夹、不创建其他文件夹；树有缺陷时它点名失败，一次性容器无论如何都被移除。`grafana-tenant.yml` 通过 `ansible-playbook --syntax-check`；`--check` 不写任何东西并跳过冒烟；看不到平台的 Grafana 容器时它在推送任何东西之前失败；一次运行不索要 vault 密码、不持有凭据；推送之后的第二次运行不拷贝任何东西。runbook 及其中文对侧描述仅规则的投递边界、上述清单表与环境覆盖范围。

## 考虑过的替代方案

**把租户文件集重写成新形态。** 本契约的上一稿：仅生产选择器、最小 JSON 看板、带线上断言的重启式应用、租户自有接触点。它输了：仅生产的范围丢掉了按环境的 telemetry-gap 告警——环境静默时唯一的警报；租户自有接触点与平台的共享接触点文件争夺同一批已存储接收端——文件 provisioning 按 uid 对照对存储的一次读取来匹配接收端，两份文件并存时空数据库上的一次启动在第二次创建处退出（实测：`alerting.notifications.contact-points.uidInUse`）；重启则把共享实例的可用性随每一次推送交到本仓库手里。修复路线保留既有规则与看板，修好 Grafana 拒收之处，把投递——对每个项目都相同——留给平台。

**接触点由本仓库交付。** 上一稿的投递那一半，单独记录是因为归属最容易被重新翻案。上面的 uid 争夺是机制；更深的理由是投递是一份对所有项目相同的配置，租户副本永远是平台所持状态之上的第二个写入者。

**把看板重写成最小 JSON。** Grafana 会补全未设置的面板与看板字段，四份导出模型比一次触碰每个文件的重写改动更少，而后者按 uid 变更还要分两次推送——在旧 uid 消失前，Grafana 13.2.1 会在每次重扫时以 `deprecatedInternalID … is already in use` 拒绝原地保存。

**经重载端点或重启应用告警文件。** `POST /api/admin/provisioning/alerting/reload` 对服务账号返回 403——端点需要组织 Admin 之上的 Grafana Admin 角色（`pkg/api/accesscontrol.go:58-74`）——重启则让本仓库随每一次推送为共享实例的在线时间负责。play 两者都不做：看板自行重扫，告警文件在平台下次应用其自身文件时生效。

**经 HTTP API 管理告警。** 脚本化推送要重新发明 provisioner 已拥有的创建、更新、删除次序，每次改动都需要凭据而非分文不取，也不再是可作为文件副本评审的动作。

**移植 NAS 实例上的看板。** 迁到 hs1 时旧数据卷被清空，那些看板读取的是[指标接线改造](../architecture/2026-10-11-metrics-wiring-runtime-source.zh.md)移除的 `process.runtime.go.*` 指标；现役看板就是重写后的那批，数据源 uid 与 runtime 指标已修正。

**生成看板。** Grafana 的 as-code 工具携带同样的面板模型，或者增加一个构建步骤：Terraform provider 与 Foundation SDK 保留该模型，collection 只服务 Grafana Cloud，Operator 仅限 Kubernetes 且不管理告警，Grafonnet 官方声明不支持，看板 v2 schema 把每个面板包进层层 `kind` 与 `spec` 包装。

**在 vmalert 里录制 ERROR 日志速率。** `type: vlogs` 的录制规则把 ERROR 计数变成普通规则可读的指标；它属于平台，而规则并不需要它：规则以 `stats` 查询读取日志库（见[日志查询的决定](../bug-fix/2026-12-26-logs-queries-carry-a-query-type-the-datasource-reads.zh.md)）。

**规则里不放看板链接。** 链接的代价是每条规则一对字段加一条注解；没有它，每条通知都要先搜一遍该打开哪个看板。

**把契约拆成每个决定一份 RFC。** 归属、文件形态、证明与检查是一份契约：在共享实例上，每一项都要靠其余各项才有意义。

## 后果

这份契约买到的：markpost 的规则与看板是可评审的文件，在任何一个字节到达 hs1 之前先对着平台自己的镜像完成证明；推送不携带凭据、不索要 vault 密码，也从不重启、重载或调用实例，markpost 的推送本身不可能把实例拽下线；平台一次重建之后，markpost 的重新入驻只是一次文件拷贝。

它付出的代价与留下的问题：

- **启动时的共享波及范围。** 任何租户的无效文件仍会在下次启动时夺走所有租户的告警，冒烟约束不了别的租户交付什么；它只约束本项目的文件。
- **生效不由我们强求。** 告警规则在平台下次应用其 provisioning 时才生效，在那之前实例继续评估它已持有的规则。平台的日志是唯一信号；本仓库既缩短不了这段滞后，也看不见它。
- **证明需要平台在线。** 冒烟针对平台容器所用的镜像运行，hs1 上的 Grafana 停机或重建中会阻塞推送——这是有意的，因为拿任何别的镜像证明文件什么也证明不了。
- **文件与后端一起落地。** telemetry-gap 规则与看板的 Runtime 行键在 `go.goroutine.count` 上，静态检查把每条查询点名的指标拿到服务端生成的清单里对照——查询点不到服务端没有发出的指标（见[断流规则的决定](../bug-fix/2026-12-25-telemetry-gap-rules-key-on-an-emitted-metric.zh.md)）。
- **带点的指标名假设平台的 collector 把 OTLP 原生转发给 VictoriaMetrics**——经过一层 Prometheus 翻译就会改名，所有查询随之沉寂。
- **阈值。** 每个阈值都是起点，存储里也没有早于平台迁到 hs1 的历史。
- **平台侧缺口。** 根策略的默认接收端是 `markpost-alerts`，实例第三个租户的全部告警因此落进 markpost 的通道；实例未设置根 URL，通知里的链接指向 localhost；mailrise 把所有收件人路由到同一个飞书机器人；实例每次启动都从 grafana.com 更新未固定版本的前置插件。以上都属于拥有投递的 devops 仓库。
- **结构检查不是 Grafana。** 它编码的是迄今发现的缺陷，而冒烟把文件加载进空存储：只在评估时才失败的规则——匹配不到任何序列的选择器、平台尚未定义的数据源——照样到达实例。加载证明文件；只有流量证明规则。
