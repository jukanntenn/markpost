# RFC：日志查询只使用日志数据源认识的查询类型

Status: implemented

[English](2026-12-26-logs-queries-carry-a-query-type-the-datasource-reads.md) | 中文

## 问题

`markpost-error-log-rate` 规则一直以暂停状态供给，而且租户文件存在多久它就暂停了多久。Grafana 对它的每一次求值尝试都回答 `input data must be a wide series but got type long`，被记作日志数据源输出告警表达式拒绝的整数帧；HTTP 看板的 ERROR 趋势面板期间应持续展示其速率。日志库——ERROR 记录，这些文件里唯一读取它的信号——在哪里都不告警。

面板也没有。它与规则带着同一条查询，画出来的是一帧 `Time`、`Line` 与 `id`：一行行日志，没有数字。

数值类型从来不是缺陷所在。规则与面板都带着 `queryType: range`。日志数据源插件只读四种类型——`instant`、`stats`、`statsRange` 与 `hits`（`pkg/plugin/query.go`；平台上为 0.32.0）——遇到别的任何值，它都走默认分支，把查询当作 instant 日志查询来执行，无论表达式带着什么管道。stats 管道回来的是日志行：字符串帧，服务端表达式在 reduce 或 threshold 读到它之前就拒绝了。而 `stats` 响应，按插件自己的代码，类型是 `numeric-multi`——一个宽序列。没有任何东西点名这个坏值：Grafana 收下文件，插件保留它，只有求值失败。

## 决定

**日志查询点名一个插件认识的类型。** [`scripts/check_grafana_files.py`](../../../../scripts/check_grafana_files.py) 把每一条打到日志数据源的查询——看板目标、规则的数据项——约束在 `instant`、`stats`、`statsRange` 与 `hits` 之内。别的值，或者没有值，在任何推送之前就是一条发现。

**ERROR 日志速率规则是一条 `stats` 查询，并且它在求值。** 它的表达式是 `service.name:~"markpost(-dev|-staging)?" severity_text:ERROR | stats by (service.name) count() as n`，`queryType: stats`：窗口内每个记录了 ERROR 的服务各一条序列。窗口是规则的 `relativeTimeRange`——五分钟——插件把它变成查询的 `start` 与 `end`。一个 reduce 节点取每条序列的最后一个值，一个 threshold 节点拿它与 10 比较，`condition` 指向 threshold。没有 ERROR 记录的服务不返回序列，`noDataState: OK` 让它保持安静。规则以 warning 级别取消暂停，持续五分钟；它的告警实例带着服务的标签，摘要点名它。

**ERROR 趋势面板是一条 `statsRange` 查询。** `… | stats by (_time:1m, deployment.environment.name) count() as n`：每个环境一条线，每个点上都是数字。

## 验证

- 平台上的 `/api/ds/query`：`stats` 与 `statsRange` 返回 `Time` 与一个数值字段，其上的 reduce 与 threshold 返回值；`range` 返回 `Time`、`Line` 与 `id`，同样的表达式在它上面失败。
- 平台上一个 scratch 文件夹里的两条一次性规则，都无法发出通知：规则自己的查询以 health `ok` 求值且无数据；同一形态改为统计所有级别后进入 pending，每个服务一个实例——`markpost-dev` 与 `markpost-staging`。两条规则与该文件夹事后均已删除。
- 推送之后，供给的规则在求值：inactive、health `ok`、未暂停。HTTP 看板上的浏览器会话加载该面板，无查询错误。
- `python3 scripts/check_grafana_files_test.py`：两个用例把 `range` 植入规则、把缺失的类型植入看板目标；第三个接受 `stats` 与 `statsRange`。

## 考虑过的替代方案

**让规则保持暂停，直到插件输出数值帧。** 插件早就在输出——stats 响应在它的代码里一直都是 `numeric-multi` 类型。它从未读过的是 `range`；等一个发布什么都修不了，还把日志库留在告警清单之外。

**在查询里加一个转浮点的管道**（`| stats … as n | math n + 0.0`）。在平台上试过：帧仍然来自日志分支，仍然被拒绝。数值的类型不是缺陷。

**在 vmalert 里把错误速率记成指标，让 Prometheus 规则来读。** 这把一条规则变成平台拥有的一个组件；[租户契约](../process/2026-12-06-grafana-tenant-contract.zh.md)已经否决过，而规则一旦请求 `stats` 就不再需要它。

**让服务端发出一个 ERROR 计数器。** 它会把信号放进指标清单，代价是在 logger 的热路径上加一个计数器，去数一个日志库已经持有的值。

**跨服务只给一个总数。** 告警说不出是哪个服务在记错误；按 `service.name` 分组不花任何代价。

## 后果

日志库进入了告警清单：某个 markpost 服务五分钟内十条 ERROR 记录，以 warning 叫人；markpost 看板的 Logs 行按环境展示速率。

代价与遗留：

- **安静是 NoData，不是零。** 五分钟内什么都没记的服务没有序列。对这条规则这是对的——管线沉默归[遥测断流规则](2026-12-25-telemetry-gap-rules-key-on-an-emitted-metric.zh.md)来抓。
- **窗口在 `relativeTimeRange` 里，不在表达式里。** 改 LogsQL 的读者会发现窗口没变；设窗口的是 `from`。
- **门禁列的是插件 0.32.0 的类型。** 哪个发布改名或新增了类型，这里就要跟着改，而检查对它不认识的类型会大声失败。
