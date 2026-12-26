# RFC：EasyTier mesh 上按域名接线的可观测性

Status: implemented

[English](2026-12-26-observability-wiring-by-name.md) | 中文

部分取代[可观测性接线改造](2026-10-04-observability-wiring-overhaul.zh.md)——它关于在何处触达 collector 与 kuma 的决定，以及 kuma 清单——该记录保留并交叉链接；并把 [staging 的规范 URL](2026-12-24-staging-canonical-url-lan-entry.zh.md) 的做法延伸到 dev。

## 问题

三项发现，同一个成因。

**每个地址都是一个特例。** 改造按生产者所处的位置为每个端点各选一个地址：dev 与 staging 经 collector 的内网单播地址（`http://192.168.5.57:4318`）触达它，production 走公网入口；kuma 的 push URL 对一个环境是 kuma 的内网地址，对另一个环境是一条公网路由；Healthchecks 的 ping 打到 staging 主机的一个端口上，好让 ping「既不依赖反向代理也不依赖证书」。dev 的规范 URL 是一个字面 IP 加端口。每个值在它的当天都对，而在 production 于 2026-12-25 加入 EasyTier mesh 的那天都错了：mesh 让每台主机到每个服务都只有一条路由，而 `*.lan.bytehome.fun` 下的域名——反向代理的入口，其通配证书在每个镜像的信任库里——在内网与 mesh 上解析得一样。

**告警清单落后于拓扑。** kuma 仍在用已退役的公网域名探测 staging 的首页，自边缘下线起就一直是红的；production 的心跳带着 `resend_interval` 2、间隔 120 s，于是每四分钟重发一次「Down」，而它的心跳正指向一条不复存在的路由；两个 `db backup (push)` 监控——投喂它们的主机 cron 任务早已删除——一直红着；staging 分组被暂停；dev 没有心跳。Healthchecks 里没有任何项目。

**production 落后一个发布。** 它运行的是 0.2.0-rc.7，而 staging 验证过的是 rc.8。

## 决定

**服务以域名相称，不用编号。** 每个环境都经反向代理在 `*.lan.bytehome.fun` 下的入口触达可观测平台：OTLP collector 是 `https://otlp.lan.bytehome.fun`（一条代理主机指向 `192.168.5.57:4318`，通配证书），Healthchecks 是 `https://hc.lan.bytehome.fun/ping/`（[`group_vars/all.yml`](../../../../devops/ansible/group_vars/all.yml)），kuma 是 `https://uptime-kuma.lan.bytehome.fun/api/push/<token>`（各环境的 vault）。dev、staging 与 production 带着相同的值。这取代了改造的决定 2 与 3：mesh 让按生产者区分形态失去了意义。dev 的规范 URL 同样是它的内网入口 `https://markpost-dev.lan.bytehome.fun`，理由与 staging 相同；发布端口继续提供服务。

**kuma 以同一形态承载三个环境。** 三个分组监控——`markpost · dev`、`markpost · staging`、`markpost · production`——各带一个首页、一个源站就绪和一个宿主心跳监控，每个目标都是域名：production 是 `https://markpost.cc`，其余是各自的内网入口。证书与域名到期通知只放在 production 的首页监控上。每个 markpost 监控都关闭重复提醒（`resend_interval` 0）：一次故障只通知一次，恢复通知为它收尾。两个 `db backup (push)` 监控已删除；实例上的 `Email (mailrise)` 通道已从每个 markpost 监控上摘除，它们各自只带飞书通道。清单即 runbook 的[监控项表](../../../../docs/monitoring.zh.md#monitors)。

**Healthchecks 持有一个项目 `markpost`。** 按 slug 共七个检查：每个环境一个 `markpost-<env>-retention`（cron `15 4 * * *`，grace 1 小时），staging 与 production 另有 `markpost-<env>-backup`（`45 4 * * *`，2 小时）与 `markpost-<env>-backup-check`（`30 5 * * *`，1 小时）——正是[发布镜像运行的排程](../architecture/2026-12-16-scheduled-jobs-ownership.zh.md)。ping key 按环境入库；通知渠道归项目。

**production 钉在 0.2.0-rc.8**，即 staging 验证过的版本。

### 操作这份清单

kuma 的管理 API 就是它的 socket.io 事件集；这次重配走的就是它——`login`、`editMonitor`、`add`、`addMonitorTag`、`deleteMonitor`、`resumeMonitor`——而非手工点选。其中三个习惯对脚本很重要：会话必须等服务器发出 `loginRequired` 之后才能发 `login`，因为处理器是在首次 `info` 推送之后才挂上的；push 监控的 token 由客户端生成并随监控项一起发送；`editMonitor` 只在监控项及其父分组都启用时才重启运行中的监控——在暂停的分组下做的修改只改变存储的行，运行中的对象仍指向旧目标，而读回接口给的是那一行，所以一次修改要靠拍来证明。实例运行期间新建的标签，要等实例重启后才进入它的 Prometheus 标签集——标签集在启动时固定，此前带该标签的监控每一拍都会记一条错误——所以为 `env:dev` 重启过一次实例。Healthchecks 的检查经其管理 API 按 slug 创建（`unique: ["slug"]`），同一请求重跑即重新应用。两个工具的状态都不在本仓库里：本记录与 runbook 的表格就是清单。

## 验证

- `otlp.lan.bytehome.fun` 提供通配证书；经它发起的不带 token 的 `POST /v1/metrics` 得到 collector 自己的 401，与直接打它的端口一致。
- kuma 读回来与 runbook 的表一致：三个分组下九个叶子监控，每个的 `resend_interval` 都是 0，两个遗留监控已不在。
- Healthchecks 列出七个检查；经 `https://hc.lan.bytehome.fun/ping/<key>/…` 对 `markpost-dev-retention` 发 `/start` 与成功 ping 均返回 200。
- 拍与行一致：staging 首页在暂停的分组下被改过存储行之后，有一整天仍在探已退役的域名，自监控重载起每一拍都是 200；实例重启过一次，此后日志里不再有标签错误。
- 各容器都信任通配证书：从三台主机的 markpost 与 postgres 容器发起的对 `hc.lan.bytehome.fun` 的 HTTPS 请求都成功，production 的经 mesh。
- 三个环境都带着这套接线在跑：dev 是从本分支构建、经 dev 镜像仓库拉取的 `v0.2.0-rc.8-12-g78d1a7b`，staging 与 production 是 `0.2.0-rc.8`。每台主机上渲染出的 `config.toml` 与 compose 文件写的都是 `otlp.lan`、`hc.lan` 与 `uptime-kuma.lan`；应用日志以 `recurring jobs started` 开场，带 `heartbeat_kuma=true` 与 `retention_healthchecks=true`；库里 `markpost-dev`、`markpost-staging` 与 `markpost` 的 `go.goroutine.count` 样本都不到一分钟新，production 的遥测断流规则由此回到 Normal；每个看板的环境选择器里都有 dev、staging 与 production。
- kuma 的三个分组读出来都是「All children up and running」：自 2026-12-25 起一直 Down 的 production 心跳在发布后一分钟收到第一拍，dev 被接受的第一拍没有发出通知。在 production 上，这次发布退役了宿主机的 cron 条目、它们的脚本与心跳 supervisor 程序；归档容器里的 crond 承载着两个备份任务。
- Healthchecks 的每个检查背后都有一次运行：dev、staging 与 production 在 04:15 UTC 的保留清扫经域名关闭了各自的检查；staging 与 production 上各手动跑了一次两个备份任务——这是它们在归档容器里的第一次——同样如此，最新的一份 production 备份是 `20261201-204514F_20261226-041536I`。

## 考虑过的替代方案

**内网上的东西继续用内网单播地址。** 放弃的理由：一本按网络位置区分条目种类的地址簿，主机每挪一次都要重写一遍——mesh 刚刚对每个值做的正是这件事。域名多花一跳代理，却在每台主机上读起来都一样。

**暂停而非删除遗留的备份监控。** 暂停的监控仍是清单：在列表里，在分组的计数里，在每一次「什么是红的」的阅读里，而再也不会有任何东西投喂它。

**保留心跳的重复提醒。** runbook 的策略一直是一次故障一条通知；production 监控上的那个值是遗留物，它把一条过期的 push URL 变成了每四分钟一张卡片。

**保留 mailrise 通道作兜底。** 落选：它在实例上已停用，且每次发送都失败——`Connection closed unexpectedly`，之前是拖住发通知的那一监控 300 秒——而 kuma 对监控挂接的每个渠道都会发送，不管渠道是否启用；即便投递成功，mailrise 也会把邮件变成同一个飞书群里的第二张卡片。兜底该去的是主通道之外的地方。

**只给 dev 一个心跳。** 首页与就绪只多两个探测，却让 dev 成为它为之彩排的那些环境的形态；只有 dev 也被同样监控，晋升才彩排到了监控。

**等镜像仓库与 mailrise 中继也改成域名后再动。** 那两处归 devops 仓库去改，仓库改域名还得先有 TLS；可观测性这条路不需要等它们。

## 后果

买到的：每个服务对每个环境只有一个值；误报的红灯消失了——staging 首页探在一个死掉的域名上、两个无人投喂的备份监控、production 心跳每四分钟一次的「Down」；production 跑上了 staging 验证过的发布。

付出的代价与遗留：

- **反向代理处在告警路径上。** 它一倒，ping 停、检查超时未到，心跳停、监控转红，导出停、遥测断流规则开火——而每个服务都好好的。这是每个服务一个入口的代价；代理自身的健康归 devops 仓库去看。
- **在内网入口后面，服务端看到的是代理，不是访客。** 实测：plain 形态下容器的 Caddy 不信任任何代理，交给 Go 的是单个值的 `X-Forwarded-For`，内容是代理这一跳自己的地址——dev 上是 `192.168.5.50`，staging 上是 compose 网络的网关——于是按 IP 分桶的限流器与审计记录在一个环境的内网入口上让所有访客共用一个地址。staging 自有了内网入口起就处于这个状态。恢复需要在 plain 形态里加一个受信任的代理跳，并为每个环境配匹配的 `trusted_proxies`，并遵循[限流规范](../../../../specs/backend/rate-limiting.zh.md)的信任模型：这是一项独立的后续工作。
- **dev 的 OAuth 回调变了。** dev 的 GitHub OAuth 应用须登记 `https://markpost-dev.lan.bytehome.fun/auth/callback`。
- **还剩两个地址，都归 devops 仓库。** dev 的镜像仓库（`192.168.5.200:5001`）与 mailrise 中继的 dev 地址（`192.168.5.200:8089`）。
