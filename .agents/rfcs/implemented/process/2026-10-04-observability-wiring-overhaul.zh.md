# RFC: Observability wiring overhaul (three-env telemetry, kuma rework, Grafana alerting)

Status: implemented

[English](2026-10-04-observability-wiring-overhaul.md) | 中文

决定 2 至 5 于 2026-12-26 被[按域名接线的可观测性](2026-12-26-observability-wiring-by-name.zh.md)修订;下文承载当前事实及其来路。

## Problem

三类发现破坏了观测栈设计时的故事:

1. **staging 的遥测从未到达。** staging 原本接公网 OTLP 入口(`otlp.bytehome.fun`),但从 staging 主机该域名解析到内网反向代理——上面没有 otlp vhost(TLS 直接失败),且 vps2 caddy 的 `remote_ip` 白名单里也只有生产机的 IP。`markpost-staging` 的 metrics、logs、traces 自栈建成起就缺席三个存储——"staging 作为晋升门"从未验证过遥测路径。
2. **kuma 推送链给出错误判决。** vault 中的 push URL 带着 kuma 复制出来的查询后缀(`?status=up&msg=OK&ping=`),而 `pgbackrest-check.py` 又用 `&` 追加了第二组 `status`/`msg`。kuma 把重复参数解析成数组,读到"非 up"的 status,把每一次真实的备份检查推送都记成 down 心跳、消息损坏为 `[object Object]`——备份监控显示 0% 可用率,而备份链本身是健康的。另一处:生产心跳的 supervisor conf 装好了却从未执行 `supervisorctl reread && update`,程序从未启动,心跳监控一条心跳都没收到。
3. **可用性之外没有任何告警,也没有环境身份。** Grafana 零告警规则、零通知接触点;日志管线把生产的 DEBUG 记录送进了 collector(otelslog 桥没有级别过滤,文件 handler 却有);遥测不带部署属性——环境区分全靠 `service.name` 后缀,而它没法干净地驱动看板与告警路由。

## Decision

1. **标准部署属性。** 每个接线环境导出 `OTEL_RESOURCE_ATTRIBUTES=deployment.environment.name=<env>`(compose 模板)。看板与告警规则按该标签切分,不再解析 `service.name`。
2. **按域名触达 collector。** 每个环境的 `otel_otlp_endpoint` 都是 `https://otlp.lan.bytehome.fun`——反向代理指向 collector `192.168.5.57:4318` 的入口,通配证书在每个镜像的信任库里:dev 与 staging 走内网,生产经主机上的 EasyTier 成员(devops 运维仓库持有)。来路:staging 于 2026-10-04 改为内网直达,用 collector 的单播地址,与 dev 当时所用相同;生产于 2026-12-25 跟上,公网入口随公网边缘的其余部分退役;此后[按域名接线的可观测性](2026-12-26-observability-wiring-by-name.zh.md)把两个地址换成同一个域名。此条取代[frp 传输 MRFC](2026-09-19-otlp-transport-frp-exposure.zh.md)中 staging 走公网的决定,自该日起连同其生产一段一并取代。
3. **裸 push URL 契约。** vault 中的 kuma URL 是不带查询后缀的裸 push 端点,并按各生产者的可达性选择主机形态——自[按域名接线的可观测性](2026-12-26-observability-wiring-by-name.zh.md)起对所有环境都是同一形态:kuma 的域名 `https://uptime-kuma.lan.bytehome.fun/api/push/<token>`,即反向代理指向其 `192.168.5.50:3001` 的入口。此前各生产者按自己所处的网络位置各带一个地址:自 2026-12-25 起是 kuma 的内网地址(`http://192.168.5.50:3001/api/push/<token>`)——staging 直连,生产经 EasyTier mesh——生产的在更早之前是公网路由(`https://uptime-kuma.bytehome.fun`),已随公网边缘退役;staging 从未走过那条路由——它到那里的出站会挂起,公网形态会静默超时。服务进程的心跳以 `?query` 追加;剩下的 kuma push URL 只有各环境的心跳 URL,备份任务改为上报 Healthchecks(见[定时任务决策](../architecture/2026-12-16-scheduled-jobs-ownership.zh.md))。
4. **心跳对称。** 服务进程在 dev、staging 与 production 同样推送心跳,按环境的 vault 变量 `kuma_heartbeat_url` 守卫;每个环境有自己的 push 监控与 vault 变量。三个环境彩排完全相同的形态。
5. **kuma 清单标准。** 三个分组监控(`markpost · dev`、`markpost · staging`、`markpost · production`)作为叶子监控的父级;每个监控带自描述标签(`env:dev` / `env:staging` / `env:production`、`service:markpost`、`layer:edge|origin|push`);命名遵循 `markpost · <env> · <对象> (<layer>)`;push 监控显式设置 retries(心跳 2);重复提醒关闭(`resend_interval` 0),一次故障只通知一次;两个 `db backup (push)` 监控随给它们供数的宿主机脚本一并退役。
6. **单一通知渠道。** 飞书,应用到全部监控。曾作为兜底与它并列的 mailrise SMTP 渠道于 2026-12-26 从 markpost 的监控上摘除:它已停用且每次发送都失败,而 kuma 对监控挂接的每个渠道都会发送(见[按域名接线的可观测性](2026-12-26-observability-wiring-by-name.zh.md))。
7. **告警归属边界。** kuma 负责边缘/源站可用性及证书与域名到期;beszel 负责主机资源;Grafana 负责应用、业务与遥测管线信号——包括监视管线自身的"遥测断流"告警。Grafana-managed 告警(接触点、通知策略、规则)在观测服务器上以代码形式 provision;规则清单记录在 runbook。Grafana OSS 不带 Feishu 接收器集成,故 Grafana 经 mailrise SMTP 网关投递(email 接触点 → apprise → 同一个飞书群);每条规则都参与评估,ERROR 日志速率规则以 `stats` 查询读取日志库(见[它自己的修复](../bug-fix/2026-12-26-logs-queries-carry-a-query-type-the-datasource-reads.zh.md))。

## Alternatives considered

- **修复 staging 的公网路径**(staging 主机加 hosts/DNS override,并把家宽出口 IP 加进 vps2 caddy 白名单)。落选:两个由外部运维持有的活动部件——内网 split-horizon DNS 和动态家宽 IP——必须永远同时正确,而这条路径的生产者代码与 LAN 直连逐字节相同;当时公网传输由生产环境全天候彩排——自 2026-12-25 起已无环境使用(决定 2)。
- **在 collector 注入部署属性**而非生产者。落选:collector 是外部运维的 handoff material,而部署环境是生产者自身的身份——仓库恰拥有这个接触点。
- **重建 kuma 监控来改名**。落选:新 push token 会废掉 vault 里的 URL,强制重存三份秘密(外加新的 staging 心跳共四份)。重命名加重新挂父级可保持 token 稳定。
- **每环境一套看板副本**。落选:三份副本静默漂移;由 `deployment.environment.name` 驱动的单套看板加多维告警规则,原生产出按环境区分的序列与告警实例。
- **用 VictoriaMetrics 内的 vmalert 做告警**。落选:多一个要 provision 的外部运维组件;Grafana-managed 告警本就能查询三个数据源、支持 provisioning 文件并有统一的通知路由。

## Consequences

换来的:staging 遥测以与生产相同的生产者代码落地,三个存储全部可见;看板与告警按标准 semconv 属性路由;两条 kuma 推送链给出真实判决,清单靠标签与分组可扩展;生产的 DEBUG 记录不再泄漏进 collector,而本地 JSONL 文件仍是崩溃通道;应用/业务层终于有了告警,且管线监视自身。

付出的:vault 中的 push URL 泄漏即需轮换(裸形态、同等保密、更简单的契约);staging 不再彩排公网传输——这一取舍在该外部运维的传输尚存时成立,2026-12-25 生产也离开后便不再有分量;观测服务器上的 Grafana provisioning 文件是 handoff material,须与 runbook 的规则清单保持同步;Grafana 告警经 mailrise 才能到达飞书,多一跳。

验证:`markpost-staging` 带着 `deployment.environment.name=staging` 出现在 VictoriaMetrics、VictoriaLogs、Jaeger;kuma 两个分组下的子监控变绿(部署后数分钟内心跳到达;备份判决在每日检查时到达 Healthchecks);把任一环境的遥测掐断十分钟会触发 telemetry-gap 告警到飞书;VictoriaLogs 中生产日志不再出现 DEBUG 记录。
