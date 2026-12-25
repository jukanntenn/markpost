# RFC：遥测断流规则以服务端实际发出的指标为键

Status: implemented

[English](2026-12-25-telemetry-gap-rules-key-on-an-emitted-metric.md) | 中文

## 问题

三条 `Telemetry gap` 规则每次求值都在开火，而其中只有 production 那条对应真实的断流。每条查询的都是 `absent_over_time(process.runtime.go.goroutines{…}[10m])`——一个服务端并不注册的指标。运行时指标是 contrib 的 `go.*` 家族（[指标接线改造](../architecture/2026-10-11-metrics-wiring-runtime-source.zh.md)）；手写的 `process.runtime.go.*` gauge 正是那次改造删掉的东西，指标库里任何环境下都没有以它们的名字存在的序列。2026-12-13 对[租户文件集的重建](../process/2026-12-06-grafana-tenant-contract.zh.md)把断流规则与看板都键在了这个已删除的名字上。

对一个无人发送的名字，`absent_over_time` 每次求值都为真。dev 与 staging 明明在上报遥测，却在通知策略的每个重复周期以 critical 叫人，而一条真实断流读起来与旁边两条误报一模一样。四个看板的 `$env` 变量键在同一个名字上，变量里因此没有任何环境，runtime 看板的 goroutine 面板一片空白。

没有任何门禁看得见它。静态检查证明的是 Grafana 能加载文件；一条查询无人发送的指标的查询，加载与求值都干干净净。[`docs/metrics.md`](../../../../docs/metrics.zh.md) 的清单由服务端的指标声明生成，早已列着真相——只是没有任何东西拿查询去比对它。

## 决定

**Grafana 查询只能点名服务端发出的指标。** [`scripts/check_grafana_files.py`](../../../../scripts/check_grafana_files.py) 读取供给树里的每一条查询——目标的 `expr`、模板变量的 `definition` 与 `query`——把每个带点的名字拿到 `docs/metrics.md` 里对照；这份清单由 [`backend/tools/metricsdoc`](../../../../backend/tools/metricsdoc/main.go) 生成。直方图按其指标名列一次；它的 `_bucket`、`_count`、`_sum` 序列均予通过。清单之外的名字在任何推送之前就是一条发现。清单缺失也是：脚本运行的位置若没有仓库里的那份，就读脚本旁边的一份，两处都没有则判失败，而不是因为缺少参照而通过——[grafana-tenant.yml](../../../../devops/ansible/grafana-tenant.yml) 会把它拷进 hs1 上 smoke 的临时目录。

**三条遥测断流规则以 `go.goroutine.count` 为键。** 它是每个环境的服务进程都按自身节奏发出的运行时 gauge，与流量无关。每个环境各一条规则——dev、staging、production——级别均为 critical，与[租户契约](../process/2026-12-06-grafana-tenant-contract.zh.md)所列完全一致。

**规则对三个环境一视同仁。** dev、staging 与 production 带着相同的规则、相同的级别；没有哪个环境是另一个的彩排，也没有哪个因为不欠正常运行时间而被静音。一条规则只在某个环境没有对应信号时才离开该环境——CDN 清除失败规则选取 staging 与 production，因为 dev 没有 Cloudflare。本次改动修复的是规则的键，规则的覆盖范围原样不动；每条查询为何还钉住 `service.name`，由租户契约解释。

业务规则原样不动。dev 与 staging 七天的遥测显示没有一条接近阈值：完全没有 5xx 序列，p95 最高 0.3 s，请求速率从未低于一小时前基线的 26%——监控探针是两个环境之下稳定的底噪。

## 验证

- `python3 scripts/check_grafana_files.py --tree devops/ansible/files/grafana/provisioning` 在本树通过（4 个看板，4 组 12 条规则）。同一个检查器在本次改动之前的树上报告 12 条发现，每一条都点名那个已删除的指标，且都落在断流规则、看板查询或看板变量里，没有一条指向别的。
- `python3 scripts/check_grafana_files_test.py`：8 个测试通过，选装的 smoke 跳过。其中两个把已删除的名字分别植入一条规则和一个看板变量；一个证明清单缺失会使检查失败。
- `ansible-playbook devops/ansible/grafana-tenant.yml`：hs1 上的 smoke 在 `docker.io/grafana/grafana:13.4.0` 上加载了这棵树。
- 推送之后，`/api/prometheus/grafana/api/v1/rules` 持有 12 条 markpost 规则，全部在求值：`Telemetry gap (dev)` 与 `Telemetry gap (staging)` 为 inactive、级别 critical；`Telemetry gap (production)` 开火、级别 critical——这是真实的断流，直到 production 部署到 mesh 上为止。

## 考虑过的替代方案

**让 dev 安静：把它的断流规则移出文件，并让 staging 的只告警。** dev 不欠任何正常运行时间——[`group_vars/dev/vars.yml`](../../../../devops/ansible/group_vars/dev/vars.yml) 写明把它弄崩是可以接受的——所以一台沉默的 dev 机器不需要叫人。放弃的理由：契约列出的是三个环境、一个级别，而一条规则看不住它离开的那个环境；正是 dev 自己的断流让它的看板一片空白，却没有任何东西说出来。

**每条规则按环境拆分，让各环境带各自的级别。** 这让规则数翻倍，去回答一个历史并未显示的问题。只有断流规则按环境各一条，因为沉默的环境是只有该环境自己才能报告的故障；业务规则把各环境合在一起，任一出事都叫人。

**拒收已删除的 `process.runtime.go.*` 名字。** 它只守住已经发生的那一次改名。让查询对照清单，守住的是服务端此后在规则与看板里的每一次改名。

**恢复手写指标，让服务端迁就规则。** 指标接线改造删掉它们，是为了一条仪表化同时服务两条管线。让服务端迁就一条错误查询是把归属倒置：清单跟随服务端的声明，查询跟随清单。

## 后果

markpost 的误报 critical 没有了：推送之后，该文件夹持有一条活动告警——production 的真实断流——而此前是三条。看板的环境变量重新有了环境——平台上的浏览器会话在它下面列出 `dev` 与 `staging`——runtime 看板的 goroutine 面板把两者都画了出来。

代价与遗留：

- **检查的是名字，不是存在。** 一个已声明却尚无记录的指标——比如首次失败之前的失败计数器——会通过检查，并在首次事件之前选不出任何序列。这正是速率规则想要的；必须凭缺失开火的规则要以一个持续流动的指标为键，断流规则因此使用运行时 gauge。
- **在生产部署之前，production 的断流是真实的。** 它正在运行的容器仍向已退役的公网入口导出；这次发布的部署会把按域名写的 collector 入口带上去。
- **告警有多响仍归平台。** 重复间隔与不发恢复通知属于所有项目共用的根通知策略；本仓库只设定 severity，仅此而已。
