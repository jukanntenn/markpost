# RFC: markpost 的单一 Grafana 看板

Status: implemented

[English](2026-12-28-one-grafana-dashboard.md) | 中文

部分取代 [Grafana 租户契约](2026-12-06-grafana-tenant-contract.zh.md)，即它关于看板的决定。该契约的其余部分保留，两条记录交叉链接。

## 问题

markpost 的遥测分散在四个 Grafana 看板上：overview、HTTP、runtime、delivery，各自带一个环境选择器和时间范围。要回答「服务健康吗，故障在哪里」，得先打开 overview，再切到另一个看板看细节，每切一次都要重建同样的上下文。overview 的八个面板里有六个重复了 HTTP 或 delivery 看板已经画过的面板。

有三个面板不携带任何随时间变化的信息：`go.config.gogc` 与 `go.processor.limit` 是常量，画出来是一条平线；`go.memory.limit` 在每个环境上都是空的，因为没有环境设置 `GOMEMLIMIT`。请求与响应体大小的直方图不回答任何运维问题：没有告警盯着它们，runbook 也从没让人去看。

运维需要的两个信号没有面板。`markpost-cdn-purge-failures` 链接到 delivery 看板却没有面板，因为没有任何面板画 CDN 清除。runbook 里 ERROR 日志率告警的排查步骤说去 ERROR 日志率面板读记录，而那个面板画的是速率，不是记录。日志面板不理会环境选择器，所以没有一个看板能从头到尾保持同一套上下文。

## 决策

### 一个页面

[`markpost-overview.json`](../../../../devops/ansible/files/grafana/provisioning/dashboards/markpost/markpost-overview.json) 是唯一的看板，标题为 `markpost`，并保留原有 uid：uid 删除后永不复用，而在 Grafana 13 上换一个 uid 要推送两次。一个环境选择器和一个时间范围约束所有面板。日志面板也跟随选择器：`deployment.environment.name` 是每种信号上都有的资源属性（[接线改造](2026-10-04-observability-wiring-overhaul.zh.md)），所以日志查询用 `${env:regex}` 过滤它。

### 顶部条带先给结论

所有行之上是七个瓦片：Alerts、Requests、5xx ratio、p95、Backlog、ERROR logs、Posts。Requests、5xx ratio 与 p95 是 HTTP 服务的 RED 信号；Backlog 是投递队列的深度；ERROR logs 统计日志库；Posts 是业务计数；Alerts 是结论。四个瓦片按盯着同一信号的告警规则的阈值给数值着色：5xx 的 5 % 与 20 %、p95 的 1 s、100 个待投递尝试、5 分钟 10 条 ERROR 记录，于是红色数值就是某条规则会叫人的数值。每个瓦片按环境各显示一个数值；只选一个环境时，还会显示一条趋势线。

有两个瓦片查询刻意与下方面板不同。Posts 统计 `increase(…[$__range])`，即所选时间范围内创建的文章数，因为对这种流量的服务，五分钟速率读出来是零。ERROR logs 是一条带显式 `_time:5m` 的 `stats` 查询：VictoriaLogs 把显式 `_time` 过滤与面板发送的时间范围取交集，所以无论看板的时间范围是多少，瓦片统计的都是最近五分钟。没有任何匹配时 `stats` 查询不返回行，所以安静的五分钟显示「No data」而不是 0。

### 各行，先症状后原因

条带之下每个领域一个可折叠的行，按排查的先后排列：HTTP（RED：按路由的请求速率、按路由的 5xx 比例、时长分位数、活跃请求数）、Delivery（随时间变化的积压、派发速率、按错误类别的失败速率、入队到派发分位数、CDN 清除）、Runtime（USE：goroutine 数、已分配内存与 GC 目标、按类型的内存）与 Logs（ERROR 日志率、最新 ERROR 记录）。HTTP 与 Delivery 默认展开；Runtime 与 Logs 默认折叠，打开之前不发出任何查询。细节目板把告警阈值画成线：5xx 比例上的 5 % 与 20 %，分位数上的 1 s，积压上的 100。布局采用经典的 `gridPos` 网格。

每条告警规则都链接到展示其信号的面板，而 Grafana 打开这类链接时，折叠行里的面板也能打开：`?viewPanel=<id>` 解析数字面板 id，并单独渲染该面板。`markpost-cdn-purge-failures` 有了自己的面板，即 CDN 清除面板（失败为红、成功为绿）；`markpost-error-log-rate` 落在 Logs 行，同一行还放着最新的五十条 ERROR 记录，由一条 `instant` 查询按最新在前取回，这正是 runbook 排查步骤让运维去读的记录。

### Alerts 瓦片按文件夹限定范围

这个瓦片是一个 Alert list 面板，按实例标签 `grafana_folder="markpost"` 过滤：Grafana 给该文件夹里的规则产生的每条告警实例都加上这个标签，平台的路由策略也用同一个判别依据（[租户契约](2026-12-06-grafana-tenant-contract.zh.md)）。它不用面板自带的「Alerts linked to this dashboard」选项：在 Grafana 13.4.0 上，该选项在服务端按 `dashboard_uid` 过滤规则，随后又在客户端按 `__dashboardUid__` 注解再过滤一遍，而规则 API 已不再返回这个注解，于是面板永远为空。

### 删掉了什么，旧看板如何下线

十个面板被删除：overview 的六个重复、两个常量面板、空的内存上限面板和请求体大小面板。`go.config.gogc`、`go.processor.limit`、`go.memory.limit` 与请求体大小直方图仍在产生；哪个环境设置了 `GOMEMLIMIT`，内存上限面板再加回来。

[`grafana-tenant.yml`](../../../../devops/ansible/grafana-tenant.yml) 推送一个看板文件，并在同一次运行中从平台移除三个退役的看板。文件消失后，Grafana 在下一次重扫时删除对应的已供给看板（Grafana 13.4.0 看板文件读取器中的 `handleMissingDashboardFiles`，且未设置 `disableDeletion`），因此 `markpost-http`、`markpost-runtime`、`markpost-delivery` 这三个 uid 不再复用。

## 验证

- `python3 scripts/check_grafana_files.py --tree devops/ansible/files/grafana/provisioning` 通过：一个看板、四组共十二条规则；每条规则的 `panelId` 都是该看板的面板。
- `python3 scripts/check_grafana_files_test.py`：九个测试通过。
- `python3 scripts/check_grafana_files.py --smoke --image grafana/grafana:13.4.0`：平台镜像 Grafana 13.4.0 恰好加载这一个看板与十二条规则。
- 一套本地栈（Grafana 13.4.0、VictoriaMetrics、VictoriaLogs 与 VictoriaLogs 数据源插件）灌入三个环境六小时的合成遥测，用 Playwright 渲染：ERROR 计数 15 在 10 的阈值下显示为红色，阈值线画出，`?viewPanel=31` 打开了折叠的 Runtime 行里的 goroutine 面板，选中两个环境后日志查询随之收窄，Alerts 瓦片列出了正在触发的规则。`GET /api/prometheus/grafana/api/v1/rules?dashboard_uid=markpost-overview` 恰好返回这十二条规则。
- 未在此验证：向平台的推送（playbook 写入前会在平台自己的镜像上验证这棵树），以及日志面板的级别列，它由数据源的级别规则决定，属于平台的配置。

## 考虑过的替代方案

**保留四个看板并用链接串起来。** 带着环境与时间范围的看板链接让每次切换只需一次点击。输在：切换本身仍在，只有一个选择器和一个时间范围才能消除它，链接只是缩短它。

**用标签页代替行。** 输在：标签页一次只显示一个分区，要把请求速率和投递积压对照着读又得切换；折叠行已经让未打开的分区不发查询。

**面板自带的「Alerts linked to this dashboard」选项。** 最先尝试。输在：Grafana 13.4.0 上它永远为空，原因见上；文件夹标签限定瓦片范围，不依赖那个注解。

**每个环境一行。** 输在：选中全部环境时每一行都变成三倍，而条带已经把各环境并排展示。

**全部环境只按路由聚合。** 输在：一条混合了各环境的线无法判断是哪个环境变慢或出错；需要归属到环境时，用选择器收窄到一个环境即可。

**Auto grid，Grafana 13.3 起的默认布局。** 输在：看板是手写的 JSON，检查器与 smoke 验证的是它已经在用的经典网格；Auto grid 会把一种未经测试的形态放到推送路径上。

## 后果

换来的是：一个页面回答有没有问题、问题在哪里。二十一个面板取代二十三个，并补上了三个缺口：CDN 清除失败规则有了面板，ERROR 日志率告警落在要读的记录旁边，正在触发的告警是页面最先展示的东西。页面默认展开的部分容纳十六个面板：条带与两个展开的行。

代价与遗留：

- **安静的 ERROR logs 瓦片显示「No data」。** 没有匹配记录时 `stats` 查询不返回行，所以计数为零时瓦片恰好什么都不显示。
- **Alerts 瓦片依赖 `grafana_folder` 标签。** 按租户契约，文件夹是 `markpost`；平台上文件夹一旦改名，瓦片就会变空。
- **三个退役的 uid。** `markpost-http`、`markpost-runtime` 与 `markpost-delivery` 永不复用。
- **五个指标不在任何看板上。** `go.config.gogc`、`go.processor.limit`、`go.memory.limit` 与两个请求体大小直方图留在清单里，供 JSON API 与 [`metrics.md`](../../../../docs/metrics.zh.md) 使用。
