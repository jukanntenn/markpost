# RFC: 定时任务归属服务进程与数据库镜像

Status: implemented

[English](2026-12-16-scheduled-jobs-ownership.md) | 中文

部分取代四份记录，各自保留并交叉链接：[WAL 归档灾难恢复 MRFC](2026-07-09-wal-archival-disaster-recovery.zh.md)（备份与检查住在镜像里；dump 与演练已移除）、[per-user 保留策略](../feature/2026-08-31-per-user-history-retention-policy.zh.md)（由谁调度清理），以及[可用性监控](../process/2026-08-30-availability-monitoring.zh.md)与[观测接线 overhaul](../process/2026-10-04-observability-wiring-overhaul.zh.md)（由谁产生心跳，以及任务监控落在哪里）。

## 问题

markpost 的周期性工作曾跑在部署宿主机上，位于发布产品的镜像之外。playbook 把六个脚本拷进应用目录，并用三种方式调度它们：五条宿主机 cron 条目（03:30 的逻辑 dump、04:15 的保留清理、04:45 的 pgBackRest 备份、05:30 的检查、每月 2 日 05:00 的恢复演练）、心跳的 supervisor 程序，以及存放 dump 的 vault 凭据的 `backup.env`。每个任务都是从宿主机经 `docker compose exec` 或 `run` 到达数据库的。由此有三个后果：

1. **宿主机承担了数据库的工作。** cron 用户需要 docker socket；dump 需要宿主机上的 `zstd` 与 `rclone`，而数据库和 pgBackRest 客户端早就在容器里；每个备份脚本还各自重新推导 compose 项目、服务名和 `--user postgres` 规则。
2. **最常见的故障是沉默。** 清理只写 `prune-retention.log`，不向任何地方上报。心跳的 supervisor conf 以 `become` 安装，而不跟一次 `supervisorctl reread && update` 程序就永远不会启动——生产的心跳监控就这样沉默过一次（[观测接线 overhaul](../process/2026-10-04-observability-wiring-overhaul.zh.md)）。备份与检查推送到两个 kuma 的 "db backup (push)" 监控，其中一个曾因重复的查询参数在链路健康时显示 0% 可用率（同一份记录）。
3. **仅凭镜像不会清理。** 过期只在 playbook 运行的地方执行：用发布镜像的自托管者会一直留着每一篇 post 和每一条投递记录，直到他们自己安排 cron 去清理。每日逻辑 dump 是全量与增量 pgBackRest 备份本已持有的数据的第三份副本；演练则在宿主机上恢复到一个用完即弃的数据目录——又是需要维护正确的宿主机状态。

## 决策

1. **服务进程调度自己的任务。** `markpost serve` 启动一个调度器（[`go-co-op/gocron/v2`](https://github.com/go-co-op/gocron)，封装在 [`backend/internal/jobs`](../../../../backend/internal/jobs/) 包里），在 goroutine 中持有两个周期任务：监听器绑定后启动，HTTP server 排空之前停止。**保留清理**是一条 cron 表达式 `15 4 * * *`（UTC）——沿用宿主机 cron 的时间——在进程内跑两遍清理，走的是与 `markpost prune-expired-posts` 和 `markpost prune-delivery-history` 相同的判定；per-user 的 `retention_days` 与全局值原样生效，清理每天都按计划执行，不论它会匹配到多少行。**心跳**是一个间隔任务，60 秒，探测容器内部的 Caddy 的 `/api/v1/ready`，把 `up` 或 `down` 推送到 kuma push 监控；只有响应体写着 `ready` 的一次才算 up，启动后第一个间隔内的失败不推送，于是 Caddy 自己的启动不会记成一次故障。
2. **定时任务向 Healthchecks 上报；可用性留在 kuma。** 清理、备份、检查各自以 `/start` 打开自己的 Healthchecks 检查，再以携带任务摘要的成功 ping 收尾，或以携带错误的 `/fail` 收尾。两个生产者都是 fail-open 的：送不出去的 ping 只记日志，绝不改变任务的结果——于是一个既没有成功也没有 `/fail` 的超时检查，就是调度器根本没在运行的信号。kuma 心跳监控保留，改由服务进程而非 supervisor 供数；kuma 的两个 `db backup (push)` 监控与 vault 里的 `kuma_backup_url` 再没有读取方。
3. **postgres 镜像持有自己的备份任务。** 每夜的备份与检查是仓库里的一个文件 [`backup.py`](../../../../devops/ansible/files/backup.py)，构建时拷入 [`postgres-archival.Dockerfile`](../../../../devops/ansible/files/postgres-archival.Dockerfile)；镜像自带的 busybox `crond` 经 `/etc/markpost/crontabs/postgres`——备份 04:45、检查 05:30——以 postgres 用户运行它，并排在 PID 1 旁边，这样任务输出能进 `docker compose logs postgres`。镜像标签取 Dockerfile 与 `backup.py` 的内容（sha256，前十二位十六进制），所以 compose 恰好在构建输入变化时重建，两者都不碰的部署保持正在运行的 postgres 不动。
4. **没有 dump，也没有容器内演练。** pgBackRest 的全量与增量备份就是副本；恢复演练在容器之外运行。
5. **部署负责清理宿主机。** playbook 移除五条退役的 cron 条目、心跳的 supervisor 程序、退役的脚本、`backup.env`、演练目录和 `__pycache__`，并且不再安装任何宿主机软件包或 supervisor 程序。

### 配置

| 键                             | 默认值                               | 含义                                                |
| ------------------------------ | ------------------------------------ | --------------------------------------------------- |
| `[retention].schedule`         | `15 4 * * *`                         | 清理的 cron 表达式（UTC）；`off` 关闭。             |
| `[retention].batch_size`       | `1000`                               | 每条语句删除的行数，与按需命令一致。                |
| `[retention].healthchecks_url` | 空                                   | 清理所对应检查的 ping URL；为空则清理照跑但不上报。 |
| `[heartbeat].url`              | `http://127.0.0.1:2053/api/v1/ready` | 每个间隔探测的就绪端点。                            |
| `[heartbeat].interval`         | `60s`                                | 两次心跳之间的时间。                                |
| `[heartbeat].kuma_url`         | 空                                   | 裸的 kuma push 端点；为空即关闭心跳。               |

之所以要有 `off`，是因为 Viper 的 `AutomaticEnv` 会忽略值为空字符串的环境变量：否则运维者设置 `MARKPOST_RETENTION__SCHEDULE=""` 时得到的仍是默认值。部署在 [`config.toml.j2`](../../../../devops/ansible/templates/config.toml.j2) 里渲染这些键，并经 compose 环境变量（`HEALTHCHECKS_BACKUP_URL`、`HEALTHCHECKS_CHECK_URL`）把两个 ping URL 交给镜像。vault 里有 ping key 却没有 `healthchecks_ping_url` 时，部署拒绝执行：模板会渲染出一个相对 URL，服务进程启动时的配置校验会拒绝它。

## 验证

在 [`backend/internal/jobs`](../../../../backend/internal/jobs/) 中，调度类测试在 `testing/synctest` 下运行，时钟从 2000-01-01 00:00 UTC 开始：`TestHeartbeatFiresImmediatelyThenEveryInterval` 钉住第一拍在启动时、下一拍在 60 秒后；`TestRetentionFiresOnItsCronSchedule` 钉住连续两天各在 04:15 UTC 清理一次。`TestNewRejectsUnschedulableJobs` 拒绝畸形的 cron 表达式与非正的间隔；`TestDisabledJobsScheduleNothing` 与 `TestOffDisablesTheSweep` 钉住未设 kuma URL 与 `off` 哨兵都不注册任何任务。`TestSweepPrunesAndReportsSuccess` 与 `TestSweepReportsFailure` 对着 testcontainers 的 Postgres 跑真实的清理，并钉住 ping——先是 `/start`，然后是写明两个删除计数的成功正文，或是携带错误的 `/fail`。`TestHealthchecksPingShapes`、`TestHealthchecksFailOpen` 与 `TestHeartbeatSurvivesAnUnreachableKuma` 钉住 fail-open：不可达或返回 503 的端点尝试三次后记日志，任务的结果不变。在 [`internal/config`](../../../../backend/internal/config/recurring_test.go) 中，`TestLoad_RecurringJobDefaults` 与 `TestLoad_MonitorTargetsComeFromEnv` 钉住默认值与 `MARKPOST_RETENTION__SCHEDULE=off` 覆盖。

[`test_backup.py`](../../../../devops/ansible/files/test_backup.py) 用假的 pgBackRest 和本地 ping 记录器驱动 `backup.py`——十三个用例：每月 1 日全量、其余日期增量；每个探测各有自己的失败消息；先 `/start`，再成功，或 `/fail` 携带任务输出与退出码；对不可达或 503 的端点尝试三次，对 404 一次也不尝试；相对的 ping URL 只记日志、任务照跑；未配置时打印提示并照样成功。[`scripts/check-ansible-templates.py`](../../../../scripts/check-ansible-templates.py) 分别在有无 vault ping key 的情况下渲染部署，钉住 ping URL、内容寻址的镜像标签，以及它们在归档档位之外不出现。

在构建出的镜像上——`postgres:17-alpine` 加上已提交的 Dockerfile 与 `backup.py`，由 compose 从一个按 playbook 部署后形态摆放的应用目录构建，配一份每分钟的 crontab 和一个假 Healthchecks 容器——任务以 postgres 用户运行，旁边是 root 所有的 crond，postgres 始终是 PID 1。失败路径（仓库尚未初始化）上两个任务都发送 `/start`，再发送携带 pgBackRest 输出的 `/fail`，并保留各自的退出码；成功路径上发送 `ok (age=50s, pg_wal segments=4)` 与带日志尾部的 `incr backup exit 0`。Healthchecks 不可达时每个 ping 尝试三次后记日志，任务照样成功；相对的 ping URL 同样只记日志（`ValueError: unknown url type`），任务照跑；未配置 ping URL 时任务打印提示并成功。`docker stop` 经入口包装脚本到达 postgres：快速关闭，退出码 0。

在构建出的应用镜像上——本分支的 `docker/Dockerfile`、经共享 socket 卷相连的 `postgres:17-alpine`，以及模板渲染出的 `config.toml`，两个监控 URL 都指向本地记录器——`migrate up` 与 `serve` 在启动两秒后以 200 回答 `/api/v1/ready`，`app-*.jsonl` 里出现 `recurring jobs started` 且带 `heartbeat_kuma=true`。`MARKPOST_HEARTBEAT__INTERVAL=5s` 与 `MARKPOST_RETENTION__SCHEDULE=* * * * *` 覆盖了文件里的值：心跳每五秒推送 `status=up&msg=ready`，postgres 停掉期间（就绪返回 503）推送 `status=down`，恢复后再回到 `up`；清扫发送 `/start` 与 `posts deleted=0 history deleted=0`。推送 URL 的主机解析不了时，每个间隔记一条 `heartbeat push failed`，别无影响。`docker compose stop` 以 `shutting down`、`server stopped` 结束，退出码 0。

## 考虑过的替代方案

- **backend 命令经 Docker SDK 驱动这些任务，并把 docker socket 挂进应用镜像。** 落选：socket 在宿主机上等同于 root，而且这个命令仍要读 compose 文件才能找到 postgres 服务——宿主机耦合只是挪了位置而非消除，应用镜像还得带上 pgBackRest 或用 `docker exec` 才能到达数据库。
- **把 pgBackRest 放进应用镜像，对数据目录做只读挂载。** 落选于一个实测事实：应用镜像基于 Alpine 3.21，其 pgBackRest 2.54.0 编译时未带 zstd，而仓库是用 zstd 压缩的。再单独做一个带客户端的镜像，还得自己跟进 postgres 的大版本。
- **在独立的仓库主机上跑 pgBackRest TLS server。** 落选：为了两个本来就与客户端同处 postgres 容器的每夜任务，多出一个服务、一套证书和一种配置类型要运维。
- **在 postgres 镜像里用 supercronic 作调度器。** 落选：镜像里已经有一个 `crond`，却还要再下载一个二进制来锁定和校验。crond 的代价改为写进文档：它只加载 root 所有的 crontab 文件，以文件名对应用户的身份运行每一条，且只有在设置了 `MAILTO=` 时才把任务输出留在容器的 stdio 上。
- **只用 robfig/cron，或 River 这类基于表的作业队列。** 落选：robfig/cron 最后一个打标签的版本是 v3.0.1（2020 年），既没有防重叠也没有带上下文的关闭；gocron v2 复用它的解析器，并加上单例模式（慢的清理被重排而非重叠）和 `ShutdownWithContext`；River 及同类需要建表和一整套 worker 模型，对两个即发即忘的任务而言太重。
- **保留逻辑 dump，改在容器内执行（`COPY … TO PROGRAM`）。** 落选：dump 仅剩的价值——一份在物理副本损坏时仍可用的逻辑副本——抵不过它独自带来的一个每夜任务、一份凭据文件和一条生命周期规则；pgBackRest 本来就保留两个全量备份集。
- **每次部署都重建归档镜像。** 落选：每次部署都付一次构建的代价，而且只要浮动的 `postgres:17-alpine` 基础镜像一变，postgres 就会被重建；内容寻址的标签只在输入变化时重建。
- **照旧把任务上报给 kuma，或 kuma 与 Healthchecks 双推。** 落选：kuma 的 push 监控只回答一个问题——心跳到没到——既不携带任务输出也没有显式的失败；而 Healthchecks 的检查持有任务的周期与宽限，记录 `/start` 与任务正文，且只有成功 ping 才转为 up；两个上报者意味着一个任务两条告警路径。

## 后果

这个决策换来的：每个定时任务都随运行它的镜像一起发布，自托管者得到的保留清理与部署环境相同；宿主机上不再有 markpost 周期性工作的 cron 条目、supervisor 程序、脚本或软件包；每个任务都有一个 Healthchecks 检查——调度器死了它就超时，任务自己失败它就读到带任务输出的 `/fail`；两个构建输入都没变的部署不会动正在运行的 postgres。

付出与遗留：

- **容器死掉的沉默换了个来源。** 心跳进了服务进程，停掉的容器不会再发 `down` 心跳；靠 kuma 自己对缺失心跳的重试窗口来发现，而边缘监控无论如何都最先看到故障。
- **两个调度器都跑在 UTC。** 宿主机 cron 跟随宿主机的时区；不在 UTC 的主机会看到任务平移相应的偏移。
- **自托管者得到一个他们没有选择过的清理。** 在发布镜像上清理默认运行，从未清理过的运维者会在第一个 04:15 UTC 被执行过期，除非设置 `[retention].schedule = "off"`。判定条件没有变：手动命令不会删除的，这里也不会删除。
- **清理不失效源站渲染缓存。** 它经仓储层判定删除，与按需 prune 命令完全一致；会顺带清掉缓存渲染的服务层 `PruneExpired` 没有任何调用方。按决定保持原样，所以被清理的 post 的渲染页面可能继续从源站缓存提供，直到该条目被淘汰或进程重启——宿主机 cron 时期的行为也是如此。
- **postgres 容器里多了一个常驻进程。** crond 以 root 运行在 PID 1 的 postgres 旁边，而入口包装脚本必须让 postgres 始终是 PID 1——`docker stop` 发信号的对象——每一次基础镜像升级都得如此。
- **镜像过旧表现为检查超时。** crond 固化在镜像里，仍在运行早于本次变更的镜像的容器没有 crond，其 Healthchecks 检查只会超时；[备份 runbook](../../../../docs/backup.zh.md) 写明了区分"crond 不在"与"任务失败"的两条命令。
- **延后事项，各自是一项后续工作：** 容器之外恢复演练的机制；B2 上 `dumps/*` 的生命周期规则及其管过的 dump 对象；清理时的缓存失效。
- **playbook 无法代劳的运维步骤。** 已于 2026-12-26 经各工具的 API 完成（见[按域名接线的可观测性](../process/2026-12-26-observability-wiring-by-name.zh.md)）：kuma 中两个 `db backup (push)` 监控已删除；Healthchecks 的 `markpost` 项目持有 `markpost-<env>-backup`、`markpost-<env>-backup-check`、`markpost-<env>-retention` 三个检查；`healthchecks_ping_key` 在每个环境的 vault 里，`healthchecks_ping_url` 在 `group_vars/all.yml` 里，对三个环境是同一个值；vault 里的 `kuma_backup_url` 已移除（`python3 scripts/vault.py remove <env> kuma_backup_url`）。退役的 `*.log` 文件留在应用目录下，由运维者自行删除。
