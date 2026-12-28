# 可用性监控

[English](monitoring.md) | 中文

markpost 的可用性由以下系统监控：自托管的 [uptime-kuma](https://github.com/louislam/uptime-kuma)（探测 dev、staging 与 production）、每个应用从自身服务器推送的反向心跳、Healthchecks（定时任务）、源站上的 Beszel agent（主机/容器指标上报到异地 hub），以及 Grafana（应用、业务与遥测链路告警）。告警到达飞书：kuma 走自己的 webhook，Grafana 经 mailrise 网关。本指南涵盖监控清单、命名、通知设置、告警归属与心跳流程。

## 探测模型

单个 URL 无法观测 CDN 前置的源站：源站宕机时缓存页仍显示正常，而仅探测源站又看不到用户实际走的边缘路径。三个观测点：

| 观测点                        | 看到什么                                                                                | 由谁承载               |
| ----------------------------- | --------------------------------------------------------------------------------------- | ---------------------- |
| 边缘路径（kuma → 公网 URL）   | 完整用户路径：DNS、Cloudflare、网关、容器、静态导出                                     | 首页监控               |
| 源站探测（kuma → 不缓存端点） | Go 进程，并经由 `/api/v1/ready` 覆盖数据库 —— `/api/v1/*` 带 `no-store`，请求会到达源站 | 就绪监控               |
| 反向心跳（应用主机 → kuma）   | 应用容器自身的本地判定，绕过 Cloudflare；无心跳意味着服务器或主机已死                   | Push 监控 + 服务器心跳 |

端点语义（`/health` 存活 vs `/ready` 就绪）见 [`api.zh.md`](api.zh.md)；两者均豁免限流（[`rate-limiting.zh.md`](rate-limiting.zh.md)）。支撑分层的 CDN 行为见 [`caching.zh.md`](caching.zh.md) 与 [`cloudflare.zh.md`](cloudflare.zh.md)。

<a id="monitors"></a>

## 监控项

**命名标准**（[按名接线的 RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.zh.md)）：监控归在三个 kuma 组监控 —— `markpost · dev`、`markpost · staging` 与 `markpost · production` —— 下，使每个环境拥有同一形态。叶子监控遵循 `markpost · <env> · <object> (<layer>)`，标签为 `env:dev`/`env:staging`/`env:production`、`service:markpost`、`layer:edge|origin|push`；侧边栏过滤与分组布局据此工作。

通用设置：心跳间隔 `60`、重试 `3`、重试间隔 `60`、挂上飞书渠道（[通知渠道](#notification-channels)）、无维护窗口（重试阈值吸收部署重启；窗口会掩盖真实故障），以及关闭重复提醒（`resend_interval` `0`：一次故障只通知一次，恢复通知即闭环）。Push 监控显式设置重试：心跳 `2`。

| 组                    | 监控                         | 类型                 | 目标 / 关键字段                                                                |
| --------------------- | ---------------------------- | -------------------- | ------------------------------------------------------------------------------ |
| markpost · dev        | dev · homepage (edge)        | HTTP(s)              | `https://markpost-dev.lan.bytehome.fun/`，状态 `200-299`                       |
| markpost · dev        | dev · origin readiness       | HTTP(s) - Json Query | `https://markpost-dev.lan.bytehome.fun/api/v1/ready`；查询 `status` == `ready` |
| markpost · dev        | dev · host heartbeat (push)  | Push                 | 间隔 `120`、重试 `2`；URL 已入 vault（见[心跳](#heartbeat)）                   |
| markpost · staging    | stg · homepage (edge)        | HTTP(s)              | `https://markpost.lan.bytehome.fun/`，状态 `200-299`                           |
| markpost · staging    | stg · origin readiness       | HTTP(s) - Json Query | `https://markpost.lan.bytehome.fun/api/v1/ready`；查询 `status` == `ready`     |
| markpost · staging    | stg · host heartbeat (push)  | Push                 | 间隔 `120`、重试 `2`，与每个环境一致                                           |
| markpost · production | prod · homepage (edge)       | HTTP(s)              | `https://markpost.cc/`，状态 `200-299`；开启证书/域名过期                      |
| markpost · production | prod · origin readiness      | HTTP(s) - Json Query | `https://markpost.cc/api/v1/ready`；查询 `status` == `ready`                   |
| markpost · production | prod · host heartbeat (push) | Push                 | 间隔 `120`、重试 `2`；URL 已入 vault（见[心跳](#heartbeat)）                   |

**Push URL 约定**：入 vault 的 push URL 是**不带查询后缀的裸**端点 —— 每个环境都是 `https://uptime-kuma.lan.bytehome.fun/api/push/<token>`，从 LAN 与 EasyTier mesh 都能到达（[按名接线的 RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.zh.md)）。服务器会追加 `?status=up|down&msg=…`。若 URL 已带 `?status=…`（kuma 复制粘贴的形式），会产生重复参数，kuma 读到的状态为 “not up”，于是每次真实推送都把监控标为 down。

在 dev 与 staging 上，所有探测都走 LAN 入口，所以入口故障会让首页与就绪一起变红，而从容器内部上报的心跳保持绿。

<a id="notification-channels"></a>

## 通知渠道

| 渠道 | kuma 设置                                         |
| ---- | ------------------------------------------------- |
| 飞书 | 类型 `Feishu`；Webhook URL = 飞书群机器人 webhook |

每个 markpost 监控都只挂这一个渠道：一次事件一张卡片。实例的 `Email (mailrise)` 渠道不挂在任何监控上 —— kuma 会向监控挂载的每个渠道发送，无论是否启用，而 mailrise 路由会在同一个飞书群里再落一张卡片（[按名接线的 RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.zh.md)）。

## 告警归属

一故障一归属 —— 四个系统不能重复呼人：

| 层                 | 归属                              | 信号                                       |
| ------------------ | --------------------------------- | ------------------------------------------ |
| 边缘 / 源站可用性  | kuma                              | 首页、源站就绪、心跳、证书/域名过期        |
| 主机资源           | beszel —— 外部运维（devops 仓库） | 磁盘、内存、CPU、agent 掉线                |
| 应用 / 业务 / 链路 | Grafana                           | RED 指标、投递积压、错误日志率、遥测无数据 |
| 定时任务           | Healthchecks                      | 保留清扫、每夜备份或备份检查超时/失败      |

markpost 的告警规则与看板位于 `devops/ansible/files/grafana/`，由独立 playbook [`grafana-tenant.yml`](../devops/ansible/grafana-tenant.yml) 推送（`ansible-playbook devops/ansible/grafana-tenant.yml`），与环境无关且幂等。markpost 只交付规则：联系点与通知策略属于平台，不在本仓库。playbook 不含 Grafana 登录；推送前它会静态校验文件（[`scripts/check_grafana_files.py`](../scripts/check_grafana_files.py)）—— 布局、Grafana 读取的键与查询：每个指标名对照 [`metrics.zh.md`](metrics.zh.md)、每条查询钉住 `service.name`、每条日志查询都是其插件读取的类型 —— 并在平台镜像的临时 Grafana 中加载。规则同样覆盖 dev、staging 与 production —— 同一批规则、同一级别；dev 只在一个选择器上例外，即 CDN 规则，因为它没有 Cloudflare。阈值是起点；两周后调优：

| 规则                                            | 条件                                        | 持续   | 级别                |
| ----------------------------------------------- | ------------------------------------------- | ------ | ------------------- |
| HTTP 5xx 占比 > 5% / 20%                        | 5xx 占请求率（5m）                          | 5m/2m  | warning/critical    |
| HTTP p95 延迟 > 1s                              | `histogram_quantile(0.95, …)`               | 10m    | warning             |
| 请求率崩塌                                      | 10m 速率 < 一小时前基线的 20%               | 10m    | critical            |
| 投递积压 > 100 / 每 15m 增长 50+                | `markpost.delivery.pending`                 | 10m/0m | warning（先行指标） |
| 投递 / CDN 刷新失败（CDN：staging、production） | 失败计数速率 > 0                            | 15m    | warning             |
| 遥测缺口（dev、staging、production）            | 10m 无 `go.goroutine.count` —— 链路本身挂了 | 0m     | critical            |
| ERROR 日志率 > 每 5m 10 条                      | 每个服务的 ERROR 记录，来自日志存储         | 5m     | warning             |

每条查询都钉住 `service.name`：存储是共享的，其他项目的序列带着相同的环境标签值。缘由与规则放弃的东西见[租户契约](../.agents/rfcs/implemented/process/2026-12-06-grafana-tenant-contract.zh.md)。

## 告警策略（kuma）

- 监控仅在连续失败约 4 分钟后才呼人（间隔 60 秒 × 重试 3）；瞬时边缘抖动与部署时容器切换保持静默。
- 恢复通知开启：down→up 转换必定通知。
- 重复提醒关闭（单运维服务；恢复通知即闭环）。
- 证书与域名过期在剩余 7/14/21 天通知。

<a id="heartbeat"></a>

## 心跳（每个环境）

服务器推送自身判定：每 60 秒探测 `http://127.0.0.1:<caddy_port>/api/v1/ready` —— 它自己的 Caddy（Caddy → Go → 数据库）—— 并把结果推给 kuma。旋钮在 config.toml 的 `[heartbeat]`（`url`、`interval`、`kuma_url`）；push URL 已入 vault。kuma 在收到 `down` 判定（应用级故障，含数据库）或推送停止（进程或主机死亡）时把监控标为 down。每个环境运行同一接线（[按名接线的 RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.zh.md)；进程内形态见[定时任务 RFC](../.agents/rfcs/implemented/architecture/2026-12-16-scheduled-jobs-ownership.zh.md)）。

仅当环境 vault 变量 `kuma_heartbeat_url` 有定义时，[`deploy.yml`](../devops/ansible/deploy.yml) 才会渲染 `kuma_url`，因此顺序为：

1. 在 kuma 里，于该环境组下加心跳监控 —— Push、间隔 120、重试 2 —— 复制其裸 push URL；持有者可伪造 up 心跳，当密钥对待。以暂停状态添加：kuma 拒绝发往暂停监控的每次推送，而重试耗尽后仍无心跳的恢复监控会被读作 down；在此之前到达的推送会把它转绿且不发通知。
2. 入 vault：`python3 scripts/vault.py set <env> kuma_heartbeat_url`（在隐藏提示处粘贴 push URL）
3. 部署：`ansible-playbook devops/ansible/deploy.yml -e target=<env> --ask-become-pass` —— 服务器一旦监听即开始推送；监控暂停期间推送会被拒绝。
4. 恢复监控；一分钟内会有推送落地。验证：应用日志（`<app_path>/data/logs/app.jsonl`，staging 与 production 上归 root 所有）含 `recurring jobs started` 且 `heartbeat_kuma=true`，且 kuma 收到心跳。

关闭心跳：删掉 vault 变量并部署。

<a id="scheduled-jobs"></a>

## 定时任务（Healthchecks）

保留清扫向 Healthchecks 检查 `markpost-<env>-retention`（cron `15 4 * * *`，UTC，宽限 1 小时）上报：每次清扫用 `/start` 打开，以带删除计数的成功 ping 或 `/fail` 收尾。postgres 容器的每夜备份任务也以同样方式向它自己的两个检查上报（[backup.zh.md](backup.zh.md)）。所有检查都住在同一个 Healthchecks 项目 `markpost` 里，通知渠道挂在那里。ping URL 由 `group_vars/all.yml` 里的 `healthchecks_ping_url` 与入 vault 的 `healthchecks_ping_key` 拼成；没有这把键时任务照常跑但不上报，且当键已入 vault 却没有以 `/ping/` 结尾的 URL 时，部署拒绝启动。

## 主机指标（Beszel）

上面的监控回答 _是否_ 故障；Beszel agent 回答 _为何_ —— 主机与各容器资源历史，并在自托管 hub 上配阈值告警。源站 agent 由 devops ops 仓库（`ansible/beszel.yml`）部署与归属，就地管理 `~/docker/beszel-agent`。设计记录：[主机指标 MRFC](../.agents/rfcs/implemented/process/2026-08-31-host-metrics-monitoring-beszel.zh.md)、[拓扑 MRFC](../.agents/rfcs/implemented/process/2026-08-31-beszel-deployment-topology.zh.md)，以及 WebSocket 接线见 [agent 令牌 MRFC](../.agents/rfcs/implemented/process/2026-10-02-beszel-agent-websocket-token.zh.md)。

## 告警分诊

| 红监控                      | 含义                                                                                    | 第一步                                                                                                     |
| --------------------------- | --------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------- |
| 用户路径 + 就绪 + 心跳      | 源站整体宕机                                                                            | SSH 到应用主机；`docker compose ps`、容器日志                                                              |
| 用户路径 + 就绪，心跳绿     | 入口路径故障 —— production 上的 Cloudflare，dev 与 staging 上的局域网反向代理；源站存活 | Cloudflare 看板，或反向代理所在主机；源站正常                                                              |
| 仅用户路径                  | 静态导出或 CDN 缓存问题                                                                 | curl 对比 `/` 与 `/api/v1/ready`；检查发布                                                                 |
| 就绪（503）+ 心跳 `down`    | 数据库故障                                                                              | `docker compose logs postgres`；查磁盘                                                                     |
| 仅心跳                      | 服务器心跳或 kuma 可达性                                                                | grep 应用日志找 `heartbeat push failed`；查 config.toml 里的 push URL                                      |
| 遥测缺口（Grafana，每环境） | 应用存活但遥测路径断了                                                                  | 从该环境查采集器可达性；观测服务器上 `docker logs otelcol`                                                 |
| ERROR 日志率（Grafana）     | 某个服务在打错误日志                                                                    | 在 markpost 看板的 Logs 行读它的记录，再看容器日志                                                         |
| Beszel agent 离线（经飞书） | 源站存活但 agent/路由/hub 故障                                                          | `docker compose -f ~/docker/beszel-agent/docker-compose.yml ps` —— devops ops 仓库拥有该 agent；hub 可达性 |

**遥测生产者令牌。** markpost 一侧是它在 hs1 上采集器共享令牌文件里的三条 bearer 令牌行 —— [`otelcol-tokens.yml`](../devops/ansible/otelcol-tokens.yml) 一次性幂等写入全部三个环境的行（`ansible-playbook devops/ansible/otelcol-tokens.yml`；在每个环境的 `otel_otlp_token` 都入 vault 前为绿且跳过）。采集器热加载该文件，无需重启。轮换 = 更新 vault 值（`python3 scripts/vault.py set <env> otel_otlp_token`），再重跑 playbook。
