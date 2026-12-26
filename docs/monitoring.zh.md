# 可用性监控

[English](monitoring.md) | 中文

markpost 的可用性由自托管的 [uptime-kuma](https://github.com/louislam/uptime-kuma) 实例从外部探测 dev、staging 与 production，并由各应用自己的服务进程反向推送心跳；Healthchecks 盯定时任务；源站上的 Beszel agent（由外部 devops 运维仓库部署并持有）另将主机与容器指标上报给异地 hub；观测服务器上的 Grafana 承载应用、业务与遥测管线告警。告警到达飞书：kuma 经自己的 webhook，Grafana 经 mailrise 网关。本 runbook 承载监控项清单、命名标准、通知渠道配置、告警归属边界与心跳的部署 / 卸载流程。

<a id="probe-model"></a>

## 探测模型

单一 URL 盯不住 CDN 前置的源站：edge 缓存的页面在源站宕机时依然保持绿色，而只盯源站的探针又看不到用户实际经过的边缘路径。监控项因此覆盖三个视点：

| 视点                          | 看到什么                                                                              | 承载者                                      |
| ----------------------------- | ------------------------------------------------------------------------------------- | ------------------------------------------- |
| 边缘路径（kuma → 公网 URL）   | 完整用户路径：DNS、Cloudflare、网关、容器、静态导出                                   | 首页监控项                                  |
| 源站探针（kuma → 未缓存端点） | Go 进程，并经 `/api/v1/ready` 触达数据库 —— `/api/v1/*` 携带 `no-store`，请求必达源站 | 就绪监控项                                  |
| 反向心跳（应用主机 → kuma）   | 应用容器自身的本地判定，完全绕过 Cloudflare；静默即服务进程或其主机死亡               | 每环境一组 Push 监控项 + 服务进程自带的心跳 |

端点语义（`/health` 存活 vs `/ready` 就绪）见 [`api-schema.zh.md`](../specs/backend/api-schema.zh.md)；两者均豁免限流（[`rate-limiting.zh.md`](../specs/backend/rate-limiting.zh.md)）。支撑分层的 CDN 行为规范在 [`caching.zh.md`](../specs/backend/caching.zh.md) 与 [`cloudflare.zh.md`](../specs/backend/cloudflare.zh.md)。

<a id="monitors"></a>

## 监控项

**命名标准**（见[按域名接线 RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.zh.md)）：监控项挂在三个 kuma 分组监控之下——`markpost · dev`、`markpost · staging` 与 `markpost · production`——每个环境形态完全一致。叶子监控命名遵循 `markpost · <env> · <对象> (<layer>)`，并打三个标签：`env:dev` / `env:staging` / `env:production`、`service:markpost`、`layer:edge|origin|push`。侧栏的 Tags 过滤与分组布局都依赖这套约定。

所有监控项的公共设置：Heartbeat Interval `60`、Retries `3`、Retry Interval `60`，挂接飞书渠道（见[通知渠道](#notification-channels)），不配维护窗口（重试阈值已吸收发版重启；维护窗口反而会把真故障静默），并且不做重复提醒（`resend_interval` 为 `0`：一次故障只通知一次，恢复通知为它收尾）。Push 监控显式设置 retries：心跳 `2`。

| 分组                  | 监控项                                  | 类型                 | 目标 / 关键字段                                                                           |
| --------------------- | --------------------------------------- | -------------------- | ----------------------------------------------------------------------------------------- |
| markpost · dev        | markpost · dev · homepage (edge)        | HTTP(s)              | URL `https://markpost-dev.lan.bytehome.fun/`，接受状态码 `200-299`                        |
| markpost · dev        | markpost · dev · origin readiness       | HTTP(s) - Json Query | URL `https://markpost-dev.lan.bytehome.fun/api/v1/ready`；Json Query `status` == `ready`  |
| markpost · dev        | markpost · dev · host heartbeat (push)  | Push                 | Interval `120`、Retries `2`；push URL 是 vault 里的秘密（见[心跳](#heartbeat)）           |
| markpost · staging    | markpost · stg · homepage (edge)        | HTTP(s)              | URL `https://markpost.lan.bytehome.fun/`，接受状态码 `200-299`                            |
| markpost · staging    | markpost · stg · origin readiness       | HTTP(s) - Json Query | URL `https://markpost.lan.bytehome.fun/api/v1/ready`；Json Query `status` == `ready`      |
| markpost · staging    | markpost · stg · host heartbeat (push)  | Push                 | Interval `120`、Retries `2`，与每个环境一致                                               |
| markpost · production | markpost · prod · homepage (edge)       | HTTP(s)              | URL `https://markpost.cc/`，接受状态码 `200-299`；开启 `markpost.cc` 的证书与域名到期通知 |
| markpost · production | markpost · prod · origin readiness      | HTTP(s) - Json Query | URL `https://markpost.cc/api/v1/ready`；Json Query `status`、运算符 `==`、期望值 `ready`  |
| markpost · production | markpost · prod · host heartbeat (push) | Push                 | Interval `120`、Retries `2`；push URL 是 vault 里的秘密（见[心跳](#heartbeat)）           |

**Push URL 契约**：vault 中的 push URL 是**裸**端点、不带查询后缀——每个环境都是 `https://uptime-kuma.lan.bytehome.fun/api/push/<token>`，内网与 EasyTier mesh 同样可达（见[按域名接线 RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.zh.md)）。服务进程追加 `?status=up|down&msg=…`。若 URL 已带一段 `?status=…`（kuma 界面复制出来的形态）会产生重复参数，kuma 把 status 读成"非 up"——每次真实推送都会把监控项打成 down。

证书与域名到期通知按 kuma 全局阈值触发（默认剩余 7/14/21 天）。dev 与 staging 的每个探测都走内网入口，所以入口故障会同时拉红首页与就绪监控，而心跳——从容器内部上报——保持绿色。

<a id="notification-channels"></a>

## 通知渠道

| 渠道 | kuma 配置                                                      |
| ---- | -------------------------------------------------------------- |
| 飞书 | Notification Type `Feishu`；Webhook URL = 飞书群机器人 webhook |

每个 markpost 监控项只挂这一个渠道：一个事件，一张卡片。实例上的 `Email (mailrise)` 通道没有挂在任何一个上——kuma 对监控项挂接的每个渠道都会发送，不管渠道是否启用，而 mailrise 的那条路终点是同一个飞书群里的第二张卡片（见[按域名接线的 RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.zh.md)）。

<a id="alert-ownership"></a>

## 告警归属

一个故障只有一个 owner——四个系统不得重复叫:

| 层                 | 归属                            | 信号                                       |
| ------------------ | ------------------------------- | ------------------------------------------ |
| 边缘 / 源站可用性  | kuma                            | 首页、源站就绪、心跳、证书/域名到期        |
| 主机资源           | beszel——外部运维（devops 仓库） | 磁盘、内存、CPU、agent 掉线                |
| 应用 / 业务 / 管线 | Grafana                         | RED 信号、投递积压、错误日志速率、遥测断流 |
| 定时任务           | Healthchecks                    | 保留清扫、每夜备份或备份检查超时未到或失败 |

markpost 的告警规则与看板位于本仓库 `devops/ansible/files/grafana/`，由独立 playbook [`grafana-tenant.yml`](../devops/ansible/grafana-tenant.yml)（`ansible-playbook devops/ansible/grafana-tenant.yml`）推送到平台（平台归外部 devops 仓库所有，位于与部署目标不同机的 hs1 上），与环境无关且幂等（未变更的文件为零操作拷贝）。markpost 只交付规则：告警发往何处——接触点与通知策略——归平台所有、对所有项目一致，不在本仓库。playbook 不持有任何 Grafana 登录凭据；在第一个字节到达平台之前，它先做静态检查（[`scripts/check_grafana_files.py`](../scripts/check_grafana_files.py)）——布局、Grafana 读取的键，以及查询本身：每条查询点名的指标都拿到服务端清单 [`docs/metrics.zh.md`](metrics.zh.md) 里对照，每条查询都钉住 `service.name`，每条日志查询都取其插件认识的类型——再用平台自己的镜像起一个一次性 Grafana 验证这些文件能被原样加载。规则对 dev、staging 与 production 一视同仁——相同的规则、相同的级别；dev 只离开一个选择器，即 CDN 规则的那个，因为它没有 Cloudflare。规则清单（阈值为起点，跑两周基线后再调）:

| 规则                                            | 条件                                        | For    | 级别                |
| ----------------------------------------------- | ------------------------------------------- | ------ | ------------------- |
| HTTP 5xx 比例超 5% / 20%                        | 5xx 占请求速率比例（5m）                    | 5m/2m  | warning/critical    |
| HTTP p95 延迟超 1s                              | `histogram_quantile(0.95, …)`               | 10m    | warning             |
| 请求速率塌陷                                    | 10m 速率 < 1 小时前基线的 20%               | 10m    | critical            |
| 投递积压超 100 / 15m 增长超 50                  | `markpost.delivery.pending`                 | 10m/0m | warning（领先指标） |
| 投递 / CDN 清除失败（CDN：staging、production） | 失败计数器速率 > 0                          | 15m    | warning             |
| 遥测断流（dev、staging、production）            | 10m 没有 `go.goroutine.count`——管线自身挂了 | 0m     | critical            |
| ERROR 日志速率超 10 条 / 5m                     | 每个服务的 ERROR 记录数，来自日志库         | 5m     | warning             |

每条查询都钉住 `service.name`：存储是共享的，别的项目的序列带着同样的环境标签取值。原因与规则的取舍见[租户契约](../.agents/rfcs/implemented/process/2026-12-06-grafana-tenant-contract.zh.md)。

<a id="alert-policy"></a>

## 告警策略（kuma）

- 监控项只在连续失败约 4 分钟后告警（间隔 60 s × 重试 3）；边缘抖动与发版时的容器切换保持静默。
- 恢复通知开启:down→up 转换一定通知。
- 不做重复提醒（单人运维服务;恢复通知闭环）。
- 证书与域名到期在剩余 7/14/21 天通知。

<a id="heartbeat"></a>

## 心跳（每个环境）

服务进程推送自己的判定：每 60 s 探测 `http://127.0.0.1:<caddy_port>/api/v1/ready` —— 容器自己的 Caddy，因此探测覆盖 Caddy → Go → 数据库 —— 并把结果推到 kuma 的 push 端点。开关是 config.toml 的 `[heartbeat]`（`url`、`interval`、`kuma_url`）；push URL 入库。`down` 判定到达（应用级故障，含数据库故障）或推送停止（进程或主机死亡）时，kuma 把监控项打成 down。启动后第一个间隔内的探测失败不推送，所以 Caddy 自己的启动不会记成一次故障。每个环境跑的都是同一套接线（见[按域名接线 RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.zh.md)；进程内形态见[定时任务 RFC](../.agents/rfcs/implemented/architecture/2026-12-16-scheduled-jobs-ownership.zh.md)）。

[`deploy.yml`](../devops/ansible/deploy.yml) 只在对应环境的 vault 变量 `kuma_heartbeat_url` 已定义时渲染 `kuma_url`，setup 顺序为:

1. 在 kuma 中把该环境的心跳监控项建在对应分组下——Push、interval 120、retries 2——再复制其**裸** push URL；持有者可伪造心跳，务必当秘密对待。建成暂停状态：kuma 拒收发给暂停监控项的每一次推送，而恢复后尚无心跳的监控项在重试用尽后读作 down；在那之前到达的第一次推送会把它直接置为 up，不发通知。
2. 入库:`python3 scripts/vault.py set <env> kuma_heartbeat_url`（在隐藏提示处粘贴 push URL）
3. 部署:`ansible-playbook devops/ansible/deploy.yml -e target=<env> --ask-become-pass`——服务进程一开始监听就推送；监控项暂停期间推送被拒。
4. 恢复监控项；一分钟内会有推送到达。验证:应用日志（`<app_path>/data/logs/app.jsonl`，在 staging 与 production 上属 root）里有带 `heartbeat_kuma=true` 的 `recurring jobs started`，且 kuma 收到心跳。

要关掉心跳，删除该 vault 变量后部署。

<a id="scheduled-jobs"></a>

## 定时任务（Healthchecks）

服务进程的保留清扫报到 Healthchecks 检查 `markpost-<env>-retention`（cron `15 4 * * *`，UTC，grace 1 小时）：每次清扫用 `/start` 打开它，再以带删除计数的成功 ping 或 `/fail` 收尾。postgres 容器里的每夜备份任务以同样方式报到另外两个检查（[docs/backup.zh.md](backup.zh.md)）。所有检查都在同一个 Healthchecks 项目 `markpost` 里，通知渠道挂在项目上。ping URL 由 `group_vars/all.yml` 的 `healthchecks_ping_url` 与入库的 `healthchecks_ping_key` 拼出；没有这把键，每个任务照跑，只是不上报；入库了这把键却没有这个 URL（须以 `/ping/` 结尾）时，部署拒绝启动。

<a id="host-metrics"></a>

## 主机指标（Beszel）

上面的监控项回答"是否活着"，Beszel agent 回答"为什么"——主机与逐容器资源历史及阈值告警，阈值配在观测服务器上的自托管 hub。源站上的 agent 由 devops 运维仓库部署并持有（`ansible/beszel.yml`），原位管理 `~/docker/beszel-agent`。设计记录:[主机指标 MRFC](../.agents/rfcs/implemented/process/2026-08-31-host-metrics-monitoring-beszel.zh.md)、[拓扑 MRFC](../.agents/rfcs/implemented/process/2026-08-31-beszel-deployment-topology.zh.md)、WebSocket 接线见[agent-token MRFC](../.agents/rfcs/implemented/process/2026-10-02-beszel-agent-websocket-token.zh.md)。

<a id="alert-triage"></a>

## 告警分诊

| 红掉的监控项                      | 含义                                                                              | 首个动作                                                                                              |
| --------------------------------- | --------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------- |
| user path + readiness + heartbeat | 源站整体宕机                                                                      | SSH 到应用主机；`docker compose ps`、容器日志                                                         |
| user path + readiness 红，心跳绿  | 入口路径故障——production 是 Cloudflare，dev 与 staging 是内网反向代理；源站还活着 | Cloudflare 控制台或反向代理所在主机；源站无恙                                                         |
| 仅 user path 红                   | 静态导出或 CDN 缓存问题                                                           | curl 对比 `/` 与 `/api/v1/ready`；检查发布                                                            |
| readiness（503）+ 心跳 `down`     | 数据库故障                                                                        | `docker compose logs postgres`；磁盘空间                                                              |
| 仅心跳红                          | 服务进程的心跳，或 kuma 可达性                                                    | 在应用日志里搜 `heartbeat push failed`；核对 config.toml 里的 push URL                                |
| 遥测断流（Grafana,按环境）        | 应用活着但遥测路径断了                                                            | 该环境到 collector 的可达性；观测服务器上 `docker logs otelcol`                                       |
| ERROR 日志速率（Grafana）         | 某个服务在记错误                                                                  | 在 HTTP 看板的 ERROR log rate 面板上读它的记录，再看容器日志                                          |
| Beszel agent 离线（经飞书）       | 源站活着但 agent/路由/hub 故障                                                    | `docker compose -f ~/docker/beszel-agent/docker-compose.yml ps`——agent 归 devops 运维仓库；hub 可达性 |

**遥测生产方 token。** markpost 在该管道中的生产方一侧，是 hs1 上 collector 共享 token 文件里属于自己的三行 bearer token——[`otelcol-tokens.yml`](../devops/ansible/otelcol-tokens.yml) 一次运行幂等写入全部三行（`ansible-playbook devops/ansible/otelcol-tokens.yml`；每个环境的 `otel_otlp_token` 入库前保持跳过、运行保持绿色）。collector 对文件热重载，不涉及重启。轮换 = 更新 vault 值（`python3 scripts/vault.py set <env> otel_otlp_token`），然后重跑该 playbook。
