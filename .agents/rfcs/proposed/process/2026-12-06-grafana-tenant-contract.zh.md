# RFC: markpost 的 Grafana 租户契约（面向线上平台）

Status: proposed

[English](2026-12-06-grafana-tenant-contract.md) | 中文

## 问题

hs1 上的 Grafana 是全体租户共用的一个实例（平台离开 NAS 时由 devops 仓库重建，存储为空、API 密钥重新签发），其 provisioning 目录下的文件是租户与它交互的唯一接口。Grafana 按名称顺序读取该目录，遇到第一个无效文件即停止；启动时 provisioning 出错会让进程退出，因此一个租户的失误会夺走所有租户的告警（`pkg/services/provisioning/provisioning.go:147-150`）。本仓库没有任何步骤在宣布文件完成之前让它们在 Grafana 上运行过。[2026-10-11 的重建](../../implemented/process/2026-10-11-grafana-tenant-rebuild.zh.md)记录为已实现，却从未到达 hs1：实例至今评估的是一套 2026-10-04 手写的、没有任何仓库追踪的配置。

在本地 Grafana 13.2.1 上与平台现有文件一起启动，重建的文件集会让进程无法启动：它的五个查询携带 `relativeTimeRange: {from: 0, to: 0}`，被 Grafana 拒绝（`pkg/services/ngalert/models/alert_query.go:69-72`）。它另有两处问题要到之后才显现：接触点复用了 receiver uid `markpost-email`，而平台的共享接触点文件已经定义了它；`policies` 条目被平台的 `policies.yaml` 覆盖，后者按名称排在后面并替换整棵策略树（`pkg/services/provisioning/alerting/notification_policy_provisioner.go:30-42`）。它的数据源 uid `victoriametrics` 与 `victorialogs` 在实例上不存在，实例的数据源是 `victoria-metrics`、`victoria-logs` 与 `jaeger`。provisioning 原样存储数据源 uid；到评估时，这样的规则以 `data source not found` 失败，显示为 error 健康状态，什么也不评估。它的八条应用规则只选择 `service.name=~"markpost(-dev|-staging)?"`、不区分环境，dev、staging 与 production 因此混进同一个数字。

实例上那套配置的毛病是另一种：每条规则只按 `deployment.environment.name` 选择，而所有租户都带这个标签。其他租户的生产流量会触发 markpost 的生产告警；staging 没有人响应，却在每次不稳定时发出告警。

## 提案

### 归属边界

本仓库拥有 markpost 的告警规则、接触点与看板。devops 仓库拥有实例：compose、数据源、SMTP 与通知策略树。租户文件因此永不携带 `policies` 或 `resetPolicies`。租户文件位于 `devops/ansible/files/grafana/provisioning/` 下，相对路径与它们在平台 provisioning 根目录下的路径一致，并沿用实例的惯例：`alerting/rules-markpost.yaml`、`alerting/contact-points-markpost.yaml`、`dashboards/markpost.yml` 与 `dashboards/json/markpost/`。看板 uid 保持在 `markpost-*` 命名空间内，删除后永不复用。

接触点保留实例当前评估的定义：名称 `markpost-alerts`，即平台通知策略将 markpost 告警路由到的接触点，内含 receiver uid `markpost-email`，一个经 mailrise 网关投递的 email 集成。通知保持在平台运维的邮件路径上。平台的共享文件 `alerting/contact-points.yaml`（devops 仓库并不渲染它）仍带着这个 receiver 的另一份内容相同的副本。文件 provisioning 按 uid 匹配 receiver，依据的是对已存储接触点的一次读取（`pkg/services/provisioning/alerting/contact_point_provisioner.go:32-68`）：读到的条目走更新，因此后应用的文件决定存储形态；没读到的条目走创建，因此两份文件并存时，空数据库上的一次启动在第二次创建处失败，Grafana 退出。playbook 的接触点断言在任何分歧上失败。从共享文件中移除 markpost 的条目是平台的后续工作。

### 仅生产告警

每条规则的每个数据源查询都同时限定 `service.name="markpost"` 与 `deployment.environment.name="production"`。前一个标签把 markpost 与其他租户分开；后一个标签让 dev 与 staging 不进入告警，那里没有人响应。两个环境在看板上仍然可见。九条规则取代实例上的十一条，全部位于 `markpost` 组，间隔一分钟：

| 规则                          | 条件                                                                  | 持续 | 级别     |
| ----------------------------- | --------------------------------------------------------------------- | ---- | -------- |
| `markpost-http-5xx-warn`      | 请求中 5xx 占比在 5m 内超过 5%                                        | 5m   | warning  |
| `markpost-http-5xx-crit`      | 请求中 5xx 占比在 2m 内超过 20%                                       | 2m   | critical |
| `markpost-http-p95`           | p95 请求时长超过 1s                                                   | 10m  | warning  |
| `markpost-http-rate-collapse` | 请求速率低于一小时前取值的 20%，两者均取 10m                          | 10m  | critical |
| `markpost-delivery-backlog`   | `markpost.delivery.pending` 超过 100                                  | 10m  | warning  |
| `markpost-delivery-failures`  | `markpost.delivery.failed_total` 增长，每个 `error_category` 一条告警 | 15m  | warning  |
| `markpost-cdn-purge-failures` | `markpost.cdn.purge_failure_total` 增长                               | 15m  | warning  |
| `markpost-error-logs`         | 5m 内出现至少一行来自 production 的 ERROR 日志                        | 无   | warning  |
| `markpost-telemetry-gap`      | 10m 内没有 `go.goroutine.count` 样本                                  | 无   | critical |

实例上有三条规则没有继任者：backlog-growth 规则重复了 backlog 规则的信号，而 backlog 规则的阈值才是响应者要处置的状态；两条按环境的 telemetry-gap 规则合并为生产一条。

### 规范文件形态

一条规则写明一个数据源查询和一个 threshold 节点，其余由 Grafana 补全的字段一律省略：`orgId`、`isPaused`、`for`、`intervalMs`、`maxDataPoints` 以及模型内部的 refId（`pkg/services/provisioning/alerting/rules_types.go:132-149`）。threshold 节点只读取 `expression` 与 `conditions[0].evaluator`（`pkg/expr/threshold.go:128-184`）。有两处约束不是默认值：每个数据源查询的 `relativeTimeRange.from` 必须大于 `to`；规则的看板链接是 `__dashboardUid__` 与 `__panelId__` 这一对注解，Grafana 由它们同时推导出规则的看板引用和每条通知里的 `DashboardURL`（`pkg/services/ngalert/models/alert_rule.go:659-673`）。有两个字段必须写明，因为 Grafana 的填补方式不同：`noDataState` 在每条规则上都是 OK，默认值 NoData 会在流量停止时告警；`execErrState` 在每条规则上都是 Error，默认值 Alerting 会把评估失败报告成规则触发，而 Error 把它报告为 `DatasourceError`。两条 5xx 规则另设 `keepFiringFor` 为 5m。

规则经 `deleteRules` 离开实例。provisioning 永不移除已离开文件的规则，而在同一个文件内删除晚于写入执行，因此只有当同一文件不再定义某个 uid 时，它才出现在 `deleteRules` 里。实例那套配置中没有继任者的七个 uid 列在其中。

### 看板

四个看板，使用最小 JSON：Grafana 会补全未设置的面板与看板字段，provisioning 只校验标题（`pkg/services/provisioning/dashboards/types.go:67-90`）。每个看板带一个常量变量 `service`，值为 markpost 各 `service.name` 取值的正则，以及一个针对 `deployment.environment.name` 的查询变量 `env`，限定在这些服务上，可多选，All 设为 `.*`。每个查询都按两者过滤，因此同一面板既能看单个环境也能看多个环境，且永不显示其他租户。绘制数字的日志面板把 `queryType` 设为 `stats` 或 `statsRange`：日志数据源的默认查询返回的是作为字符串的日志行，时间序列面板无法绘制。5xx 占比以请求速率为分母，并加上 `or (0 * <该速率>)`，有流量而无错误时画出 0；单写商式在这里没有序列，没有线条会被读成没有数据。provider 把 `allowUiUpdates` 设为 false、`updateIntervalSeconds` 设为 30：取值不大于 10 时 Grafana 改为监视文件系统而非轮询，而监视事件不保证能穿过 Docker bind mount。看板 uid 不能原地更改：Grafana 13.2.1 在每次重扫时以 `deprecatedInternalID … is already in use` 拒绝保存并保留旧看板，文件夹断言会点名它。改 uid 要分两次推送——先让文件离开，provider 在下次重扫时删掉该看板，再让文件带着新 uid 回来。

### 推送与证明

[`grafana-tenant.yml`](../../../../devops/ansible/grafana-tenant.yml) 以 inventory 用户身份把白名单内的每个文件复制到平台 provisioning 根目录下的对应路径，不使用 become：hs1 上的这棵目录树归该用户所有。看板在 provider 下次重扫时生效。告警 provisioning 没有文件监视器，其重载端点又只留给 Grafana 管理员——服务账号无法担任的角色（`pkg/api/accesscontrol.go:58-74`）——因此 play 重启 Grafana 容器，那也是平台应用自身文件的时刻。只有推送或清理确实改动了什么才会重启；`-e grafana_force_restart=true` 可强制重启。重启后 Grafana 若退出或陷入重启循环，play 把它改动的文件放回去并在这些文件上重新启动 Grafana；仍在启动中的 Grafana 则保留推送的文件不动。

断言通过 Admin 角色的 Grafana 服务账号 token 读取实例，该 token 以 `grafana_api_token` 入库（vault 身份 `markpost-observability`）；没有它，play 在推送任何文件之前就失败，因为一次绿色的运行会让旧规则继续评估。任何一项不符都令运行失败并点名不符之处：文件夹恰好容纳四个看板 uid；每条规则都在本次运行开始之后被评估过——启动之后 API 先应答的是数据库恢复的评估结果——文件夹恰好容纳九个规则 uid，无一暂停、无一处于 error 健康状态；接触点 `markpost-alerts` 恰好容纳仓库交付的 receiver，并且被通知策略点名——在根部或在某条路由里。Grafana 没有回来时，运行带着 Grafana 自己的 error 日志行失败，这些行点名了文件。

### 结构检查

`scripts/check_grafana_tenant.py` 由 prek 与 CI 在租户文件和 playbook 上运行。它对照实例的三个数据源解析每个数据源 uid，拒绝 `from` 不大于 `to` 的数据源查询，要求规则的每个序列选择器都带两个生产选择器、看板查询的每个序列选择器都带两个看板变量，沿每条规则的看板与面板注解进入看板文件核对，并要求每条规则 `noDataState` 为 OK、`execErrState` 为 Error。日志查询喂给规则时只能用 `queryType` `stats`，喂给绘制数字的面板时只能用 `stats` 或 `statsRange`。它还守住租户的命名空间：每个 uid 与接触点名称都以 `markpost-` 开头，没有 uid 既被删除又被定义，租户文件不携带 `policies`，每个看板 provider 以高于十秒监视阈值的间隔轮询并拒绝 UI 编辑，playbook 的白名单恰好列出租户目录树的每个文件、不多不少。

### 日志告警

这套栈上只有一种日志查询能进入告警规则：即时 `stats` 查询（`queryType: stats`），它返回阈值需要的单个数字。日志数据源的默认查询返回日志行，评估时以 `input data must be a wide series but got type long` 失败；`statsRange` 查询返回时间序列，以 `looks like time series data, only reduced data can be alerted on` 失败。评估失败表现为 error 健康状态，并在 `execErrState` 为 Error 时以 `DatasourceError` 到达接触点。`markpost-error-logs` 统计 production 五分钟内的 ERROR 行数；本决定之前七天 production 没有写过 ERROR 行，因此阈值为一行。

## 考虑过的替代方案

**原地修复 2026-10-11 的文件集。** 修好 receiver uid、时间范围、数据源 uid 与 policies 条目后它能够启动。但它保留了其余一切让它难以评审的东西：把每个默认值都写出来的导出模型、包含三条按环境 gap 规则的十二条规则，以及把 dev、staging 与 production 算作同一个数字的应用规则。

**移植 NAS 实例上的看板。** 迁到 hs1 时旧数据卷被清空，而那些看板读取的是[指标接线改造](../../implemented/architecture/2026-10-11-metrics-wiring-runtime-source.zh.md)移除的 `process.runtime.go.*` 指标，没有可匹配的东西剩下；四个看板按后端现在发布的指标编写。

**在通知策略里静默非生产告警。** 一条丢弃非生产环境告警的路由，让规则照样评估它们：告警列表仍会塞满 staging 实例，而且租户无法拥有策略树。在选择器里限定生产，则根本不会产生需要路由的实例。

**经 Grafana 的 webhook receiver 投递到飞书。** Grafana 没有飞书集成；它的 webhook receiver 配合自定义 payload 已在本地验证能发送交互式卡片，触发时为红色，恢复时为绿色。它把机器人 URL 从 mailrise 挪进平台拥有的 Grafana 环境。暂缓：通知保持在平台运维的邮件路径上。

**生成看板。** Grafana 的 as-code 工具（Terraform provider、Foundation SDK、Operator、Ansible collection）携带同样的面板模型，或者增加一个构建步骤；collection 只服务 Grafana Cloud，Operator 仅限 Kubernetes 且不管理告警，Grafonnet 官方声明不支持。看板 v2 schema 把每个面板包进层层 `kind` 与 `spec` 包装，并单独声明布局。对四个看板而言，最小 JSON 是最短的受支持形态。

**经重载端点应用告警文件。** `POST /api/admin/provisioning/alerting/reload` 无需重启即可重新读取告警文件，但 Grafana 只把它授予 Grafana 管理员角色，而服务账号最高只能到组织 Admin：端点返回 403。用人类管理员的 basic-auth 凭据可以通过，代价是把个人凭据放进部署路径。重启不需要任何服务账号无法持有的权限。

**经 HTTP API 管理告警。** 脚本化推送要重新发明 provisioner 已经拥有的创建、更新、删除次序，每次改动都需要 Admin 凭据而不只是读取结果，也不再是可作为文件副本评审的动作。

**在 vmalert 里录制 ERROR 日志速率。** `type: vlogs` 的录制规则把 ERROR 计数变成普通规则可读的指标。它属于平台，而即时 `stats` 查询不需要这一跳。

**规则里不放看板链接。** 链接的代价是每条规则一对注解；没有它，每条通知都要先搜一遍该打开哪个看板。

**把契约拆成每个决定一份 RFC。** 归属、作用域、文件形态与推送是一份契约：在共享实例上，每一项都要靠其余各项才有意义。

## 验收标准

在本地以平台现有文件启动 Grafana 13.2.1、VictoriaMetrics v1.151.0 与 VictoriaLogs v1.52.0，推送的文件集加载成功：文件夹 `markpost` 容纳四个看板与九条规则，接触点 `markpost-alerts` 只容纳 receiver `markpost-email`。`env` 取 All、只取 production、同时取 production 与 staging 时，每个面板都绘出数据。来自 staging、dev 与另一个租户的流量让所有规则保持 Normal；生产心跳丢失后 `markpost-telemetry-gap` 触发，production 出现一行 ERROR 后 `markpost-error-logs` 触发，一条通知到达 email 接触点，恢复后跟一条 resolved 通知。再次启动不改变任何状态。

`grafana-tenant.yml` 通过 `ansible-playbook --syntax-check`。在那个 Grafana 上运行：第一次运行重启容器并通过，第二次运行既不改动任何东西也不重启。没有 token 时它在推送之前就失败。其断言点名处于 error 健康状态的规则、本次运行开始后未被评估的规则、缺失的规则和被暂停的规则；文件夹检查点名缺失或多余的看板。Grafana 拒收的文件让 Grafana 继续运行在它原先持有的文件上，运行以点名该文件的那一行失败。

`scripts/check_grafana_tenant.py` 在提交的文件上通过，指向 2026-10-11 的文件集时报告它的每一类缺陷，并对其单元套件点名的每种缺陷失败。runbook 及其中文对侧文件描述上述九条规则与归属。

## 风险

**共享的波及范围。** 任何租户的无效文件仍会在下次启动时夺走所有租户的告警，而 playbook 的重启正是这样一次启动。容器退出时，play 撤销自己改动的文件，Grafana 在约一分半钟内重新在它们上面运行起来；别的租户的文件不归这个 play 撤销，只在评估时失败的文件则让实例保持运行、让本次运行保持红色。结构检查与推送前的本地加载降低了概率，但对其他租户没有约束力。

**顺序。** runtime 看板与 telemetry-gap 规则读取[指标接线改造](../../implemented/architecture/2026-10-11-metrics-wiring-runtime-source.zh.md)发布的 `go.*` 指标。仍导出 `process.runtime.go.*` 的后端会让看板空白、规则持续触发。租户文件集与该后端同时或在其之后部署，也在平台把 markpost 的 receiver 从它的共享接触点文件里去掉之后部署：两份文件并存时，Grafana 无法在空数据库上启动。

**阈值。** 每个阈值都是起点，存储里也没有早于平台迁到 hs1 的历史。rate-collapse 规则还会忽略低于每秒 0.005 个请求的一小时前基线，因此从近乎零流量发生的塌陷不触发任何告警。

**平台侧缺口。** 根策略的默认 receiver 是 `markpost-alerts`，而唯一的路由属于 progress，因此实例的第三个租户 wakewake 的全部告警都落进 markpost 的通道；实例未设置根 URL，通知里的链接指向 localhost；mailrise 把所有收件人路由到同一个飞书机器人；实例每次启动都从 grafana.com 更新未固定版本的前置插件，因此每次应用租户文件的重启都依赖那条网络通路。以上都属于 devops 仓库。

**结构检查不是 Grafana。** 它编码的是迄今发现的缺陷。只有把文件加载进 Grafana 才能证明它们。
