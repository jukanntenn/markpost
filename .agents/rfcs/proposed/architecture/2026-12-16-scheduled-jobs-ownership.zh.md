# RFC: 定时任务归属服务进程与数据库镜像

Status: proposed

[English](2026-12-16-scheduled-jobs-ownership.md) | 中文

部分取代四份记录，各自保留并交叉链接：[WAL 归档灾难恢复 MRFC](../../implemented/architecture/2026-07-09-wal-archival-disaster-recovery.zh.md)（备份与检查移入镜像；dump 与演练移除）、[per-user 保留策略](../../implemented/feature/2026-08-31-per-user-history-retention-policy.zh.md)（由谁调度清理），以及[可用性监控](../../implemented/process/2026-08-30-availability-monitoring.zh.md)与[观测接线 overhaul](../../implemented/process/2026-10-04-observability-wiring-overhaul.zh.md)（由谁产生心跳，以及任务监控落在哪里）。

## 问题

markpost 的周期性工作跑在部署宿主机上，位于发布产品的镜像之外。playbook 把六个脚本拷进应用目录，并用三种方式调度它们：五条宿主机 cron 条目（03:30 的逻辑 dump、04:15 的保留清理、04:45 的 pgBackRest 备份、05:30 的检查、每月 2 日 05:00 的恢复演练）、心跳的 supervisor 程序，以及存放 dump 的 vault 凭据的 `backup.env`。每个任务都是从宿主机经 `docker compose exec` 或 `run` 到达数据库的。由此有三个后果：

1. **宿主机承担了数据库的工作。** cron 用户需要 docker socket；dump 需要宿主机上的 `zstd` 与 `rclone`，而数据库和 pgBackRest 客户端早就在容器里；每个备份脚本还各自重新推导 compose 项目、服务名和 `--user postgres` 规则。
2. **最常见的故障是沉默。** 清理只写 `prune-retention.log`，不向任何地方上报。心跳的 supervisor conf 以 `become` 安装，而不跟一次 `supervisorctl reread && update` 程序就永远不会启动——生产的心跳监控就这样沉默过一次（[观测接线 overhaul](../../implemented/process/2026-10-04-observability-wiring-overhaul.zh.md)）。备份与检查推送到两个 kuma 的 "db backup (push)" 监控，其中一个曾因重复的查询参数在链路健康时显示 0% 可用率（同一份记录）。
3. **仅凭镜像不会清理。** 过期只在 playbook 运行的地方执行：用发布镜像的自托管者会一直留着每一篇 post 和每一条投递记录，直到他们自己安排 cron 去清理。每日逻辑 dump 是全量与增量 pgBackRest 备份已持有数据的第三份副本；演练则在宿主机上恢复到一个用完即弃的数据目录——又是需要维护正确的宿主机状态。

## 提案

1. **服务进程调度自己的任务。** `markpost serve` 启动一个调度器（`go-co-op/gocron/v2`，封装在新的 `backend/internal/jobs` 包里），在 goroutine 中持有两个周期任务：监听器绑定后启动，HTTP server 排空之前停止。**保留清理**是一条 cron 表达式 `15 4 * * *`（UTC）——沿用宿主机 cron 的时间——在进程内跑两遍清理，走的是与 `markpost prune-expired-posts` 和 `markpost prune-delivery-history` 相同的判定；per-user 的 `retention_days` 与全局值原样生效，清理每天都按计划执行，不论它会匹配到多少行。**心跳**是一个间隔任务，60 秒，探测容器内部的 Caddy 的 `/api/v1/ready`，把 `up` 或 `down` 推送到 kuma push 监控；只有响应体写着 `ready` 的一次才算 up，启动后第一个间隔内的失败不推送，于是 Caddy 自己的启动不会记成一次故障。
2. **定时任务向 Healthchecks 上报；可用性留在 kuma。** 清理、备份、检查各自以 `/start` 打开自己的 Healthchecks 检查，再以携带任务摘要的成功 ping 收尾，或以携带错误的 `/fail` 收尾。两个生产者都是 fail-open 的：送不出去的 ping 只记日志，绝不改变任务的结果——于是一个既没有成功也没有 `/fail` 的超时检查，就是调度器根本没在运行的信号。kuma 的两个 `db backup (push)` 监控与 vault 里的 `kuma_backup_url` 退役；kuma 心跳监控保留，改由服务进程而非 supervisor 供数。
3. **postgres 镜像持有自己的备份任务。** `pgbackrest-backup.py` 与 `pgbackrest-check.py` 合并为仓库里的一个文件 `backup.py`，构建时拷入 `postgres-archival.Dockerfile`；镜像自带的 busybox `crond` 经 `/etc/markpost/crontabs/postgres` 在原来的时刻以 postgres 用户运行它，并排在 PID 1 旁边，这样任务输出能进 `docker compose logs postgres`。镜像标签取 Dockerfile 与 `backup.py` 的内容（sha256，前十二位十六进制），所以 compose 恰好在构建输入变化时重建，两者都不碰的部署保持正在运行的 postgres 不动。
4. **dump 与容器内演练移除。** pgBackRest 的全量与增量备份就是副本。恢复演练迁到容器之外；其机制是待定的后续事项（见风险）。
5. **部署清理宿主机。** playbook 移除五条退役的 cron 条目、心跳的 supervisor 程序、退役的脚本、`backup.env`、演练目录和 `__pycache__`，并且不再安装任何宿主机软件包或 supervisor 程序。

### 配置

| 键 | 默认值 | 含义 |
| --- | --- | --- |
| `[retention].schedule` | `15 4 * * *` | 清理的 cron 表达式（UTC）；`off` 关闭。 |
| `[retention].batch_size` | `1000` | 每条语句删除的行数，与按需命令一致。 |
| `[retention].healthchecks_url` | 空 | 清理所对应检查的 ping URL；为空则清理照跑但不上报。 |
| `[heartbeat].url` | `http://127.0.0.1:2053/api/v1/ready` | 每个间隔探测的就绪端点。 |
| `[heartbeat].interval` | `60s` | 两次心跳之间的时间。 |
| `[heartbeat].kuma_url` | 空 | 裸的 kuma push 端点；为空即关闭心跳。 |

之所以要有 `off`，是因为 Viper 的 `AutomaticEnv` 会忽略值为空字符串的环境变量：否则运维者设置 `MARKPOST_RETENTION__SCHEDULE=""` 时得到的仍是默认值。

## 考虑过的替代方案

- **backend 命令经 Docker SDK 驱动这些任务，并把 docker socket 挂进应用镜像。** 落选：socket 在宿主机上等同于 root，而且这个命令仍要读 compose 文件才能找到 postgres 服务——宿主机耦合只是挪了位置而非消除，应用镜像还得带上 pgBackRest 或用 `docker exec` 才能到达数据库。
- **把 pgBackRest 放进应用镜像，对数据目录做只读挂载。** 落选于一个实测事实：应用镜像基于 Alpine 3.21，其 pgBackRest 2.54.0 编译时未带 zstd，而仓库是用 zstd 压缩的。再单独做一个带客户端的镜像，还得自己跟进 postgres 的大版本。
- **在独立的仓库主机上跑 pgBackRest TLS server。** 落选：为了两个每夜任务，多出一个服务、一套证书和一种配置类型要运维，而这两个任务本来就和客户端一起待在 postgres 容器里。
- **在 postgres 镜像里用 supercronic 作调度器。** 落选：镜像里已经有一个 `crond`，却还要再下载一个二进制来锁定和校验。crond 的代价改为写进文档：它只加载 root 所有的 crontab 文件，以文件名对应用户的身份运行每一条，且只有在设置了 `MAILTO=` 时才把任务输出留在容器的 stdio 上。
- **只用 robfig/cron，或 River 这类基于表的作业队列。** 落选：robfig/cron 最后一个打标签的版本是 v3.0.1（2020 年），既没有防重叠也没有带上下文的关闭；gocron v2 复用它的解析器，并加上单例模式（慢的清理被重排而非重叠）和 `ShutdownWithContext`；River 及同类需要建表和一整套 worker 模型，对两个即发即忘的任务而言太重。
- **保留逻辑 dump，改在容器内执行（`COPY … TO PROGRAM`）。** 落选：dump 仅剩的价值——一份在物理副本损坏时仍可用的逻辑副本——抵不过它独自带来的一个每夜任务、一份凭据文件和一条生命周期规则；pgBackRest 本来就保留两个全量备份集。
- **每次部署都重建归档镜像。** 落选：每次部署都付一次构建的代价，而且只要浮动的 `postgres:17-alpine` 基础镜像一变，postgres 就会被重建；内容寻址的标签只在输入变化时重建。
- **照旧把任务上报给 kuma，或 kuma 与 Healthchecks 双推。** 落选：kuma 的 push 监控只回答一个问题——心跳到没到——既不携带任务输出也没有显式的失败；而 Healthchecks 的检查持有任务的周期与宽限，记录 `/start` 与任务正文，且只有成功 ping 才转为 up；两个上报者意味着一个任务两条告警路径。

## 验收标准

- 部署之后，宿主机上没有任何备份或清理相关的 cron 条目、没有心跳的 supervisor conf、也没有那六个脚本：playbook 曾安装的条目、程序和文件由部署本身移除。
- 清理在 `markpost serve` 内按 `[retention].schedule` 运行，删除的内容与两个 prune 命令在 per-user 与全局保留策略下的删除完全一致，并在配置了 ping URL 时把结果上报到 Healthchecks。
- 心跳每个 `[heartbeat].interval` 在容器内探测一次 `/api/v1/ready`，并在配置了 push URL 时把判决推送到 kuma。
- 归档镜像通过自带的 crond 以 postgres 用户在 04:45 运行备份、05:30 运行检查，两者都上报到 Healthchecks，且 Healthchecks 不可达不改变任务的结果。
- 不再做逻辑 dump，容器内不再运行演练；演练的继任方案在此记为延后项。

## 风险

- **容器死掉的沉默换了个来源。** 心跳进了服务进程，停掉的容器不会再发 `down` 心跳；靠 kuma 自己对缺失心跳的重试窗口来发现，而边缘监控无论如何都最先看到故障。
- **两个调度器都跑在 UTC。** 宿主机 cron 跟随宿主机的时区；不在 UTC 的主机会看到任务平移相应的偏移。
- **自托管者得到一个他们没有选择过的清理。** 在发布镜像上清理默认运行，从未清理过的运维者会在第一个 04:15 UTC 被执行过期，除非设置 `[retention].schedule = "off"`。判定条件没有变：手动命令不会删除的，这里也不会删除。
- **清理不失效源站渲染缓存。** 它经仓储层判定删除，与按需 prune 命令完全一致；会顺带清掉缓存渲染的服务层 `PruneExpired` 没有任何调用方。按决定保持原样，所以被清理的 post 的渲染页面可能继续从源站缓存提供，直到该条目被淘汰或进程重启——宿主机 cron 时期的行为也是如此。
- **postgres 容器里多了一个常驻进程。** crond 以 root 运行在 PID 1 的 postgres 旁边，而入口包装脚本必须让 postgres 始终是 PID 1——`docker stop` 发信号的对象——每一次基础镜像升级都得如此。
- **镜像过旧表现为检查超时。** crond 固化在镜像里，仍在运行早于本次变更的镜像的容器没有 crond，其 Healthchecks 检查只会超时；runbook 写明了区分"crond 不在"与"任务失败"的两条命令。
- **延后事项，各自是一项后续工作：** 容器之外恢复演练的机制；B2 上 `dumps/*` 的生命周期规则及其管过的 dump 对象；清理时的缓存失效。
- **playbook 无法代劳的运维步骤。** 在 kuma 中删除两个 `db backup (push)` 监控；在 Healthchecks 中创建 `markpost-<env>-backup`、`markpost-<env>-backup-check`、`markpost-<env>-retention` 三个检查；把 `healthchecks_ping_key` 写入 vault、`healthchecks_ping_url` 写入 `group_vars/<env>/vars.yml`；移除 vault 里的 `kuma_backup_url`（`python3 scripts/vault.py remove <env> kuma_backup_url`）；退役的 `*.log` 文件留在应用目录下，由运维者自行删除。
