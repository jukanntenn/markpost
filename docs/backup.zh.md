# 备份与恢复

[English](backup.md) | 中文

markpost 灾难恢复备份的运维指南：pgBackRest WAL 归档到 Backblaze B2，每夜的备份与健康检查在 postgres 容器内运行（设计与取舍见[WAL 归档 MRFC](../.agents/rfcs/implemented/architecture/2026-07-09-wal-archival-disaster-recovery.zh.md)；各定时任务由哪个组件运行并上报见[定时任务 RFC](../.agents/rfcs/implemented/architecture/2026-12-16-scheduled-jobs-ownership.zh.md)；当前态势见 [`specs/backend/disaster-recovery.md`](../specs/backend/disaster-recovery.zh.md)）。档位覆盖 **staging 与生产** —— staging 是晋升门，必须演练生产形态 —— 各自对着自己的桶，在该环境的 vault 定义 `b2_repo_key_id` 时激活；此前部署与备份前的管线逐字节一致。dev 不跑备份。

<a id="b2-provisioning"></a>

## B2 供给（每环境一次，首次激活前）

1. 建该环境的桶 —— `markpost-backups`（生产）或 `markpost-backups-staging`（staging）—— 并**开启版本化**：失陷的主机此后只能新增对象，改写不了历史。
2. 建限定该桶的应用密钥，能力只给 `writeFiles`、`readFiles`、`listFiles`，**不给 `deleteFiles`** —— 过期由 B2 服务端生命周期执行，不经这把键。
3. 为 `markpost/`（pgBackRest 仓库）前缀加一条生命周期规则：交给仓库自身的 `repo1-retention-full=2` 管理，非当前版本 30 天过期兜底。
4. 把密钥对写入 vault（见 [vault 小节](#vault-variables)）并部署。

<a id="vault-variables"></a>

## Vault 变量

每环境一对 —— 下面是生产；staging 同法，写入 `group_vars/staging/vault.yml`、用该桶的键：

```sh
python3 scripts/vault.py set production b2_repo_key_id b2_repo_app_key
```

再有两个变量时，每夜任务会报到 Healthchecks：环境 vault 里的 `healthchecks_ping_key` —— 存放这些检查的 Healthchecks 项目的 ping key —— 以及 `group_vars/all.yml` 里的 `healthchecks_ping_url` —— 每个环境都按域名可达的 ping 端点 `https://hc.lan.bytehome.fun/ping/`。没有这把键，任务照跑但不上报，结果只能从 `docker compose logs postgres` 的输出里看。

`markpost` 项目按 slug 存放着 staging 与 production 的这两个检查，经管理 API 创建（`POST /api/v3/checks/`，带项目的读写 key 与 `unique: ["slug"]`，同一请求重跑即原地更新）；保留清扫的检查归 runbook（[docs/monitoring.zh.md](monitoring.zh.md#scheduled-jobs)）。每次运行用 `/start` 打开自己的检查，再以成功 ping 收尾，或以带任务输出的 `/fail` 收尾；送不出去的 ping 只记日志、绝不让任务失败，所以检查超时未到本身就是告警。检查设置：

| Slug                          | 计划（cron，UTC） | Grace  |
| ----------------------------- | ----------------- | ------ |
| `markpost-<env>-backup`       | `45 4 * * *`      | 2 小时 |
| `markpost-<env>-backup-check` | `30 5 * * *`      | 1 小时 |

<a id="activation"></a>

## 首次激活（安全顺序）

部署会施加归档 GUC（`archive_mode=on` 需要的重启正是一次容器重建）。部署后立即初始化 stanza 并做首次全量 —— 没有基础备份的 WAL 累积不可用：

```sh
docker compose exec --user postgres postgres pgbackrest --stanza=markpost stanza-create
docker compose exec --user postgres postgres pgbackrest --stanza=markpost backup --type=full
docker compose exec --user postgres postgres pgbackrest --stanza=markpost check
```

<a id="schedule"></a>

## 常态计划（postgres 容器内，谷段）

| 时间 (UTC) | 任务               | 内容                                           |
| ---------- | ------------------ | ---------------------------------------------- |
| 每日 04:45 | `backup.py backup` | 增量；每月 1 日全量                            |
| 每日 05:30 | `backup.py check`  | 归档往返检查 + 26 小时新鲜度 + pg_wal 增长绊线 |

`postgres-archival` 镜像里的 crond 以 postgres 用户跑这两个任务，输出落在 `docker compose logs postgres`。镜像标签由 `postgres-archival.Dockerfile` 与 `backup.py` 的内容决定，所以只有这两个文件之一变化时 compose 才重建镜像。

pgBackRest 的全量与增量备份是仅有的副本：没有逻辑转储，也没有排定恢复演练 —— 两者的后续事项都记在[定时任务 RFC](../.agents/rfcs/implemented/architecture/2026-12-16-scheduled-jobs-ownership.zh.md)里。

RPO 由 WAL 尾巴界定（`archive_timeout=300` → ≤ 5 分钟写入）；RTO 约 30–45 分钟，前提是 3 Mbps 的恢复下载。

<a id="disaster-recovery"></a>

## 灾难恢复手册

1. 开通替代 VPS 并照常部署（vault 带 B2 凭据，归档档位随之就位）。
2. 动数据目录前先停 postgres：`docker compose stop postgres`。
3. 恢复最新备份集：`docker compose run --rm --entrypoint pgbackrest postgres --stanza=markpost restore`（`pgdata` 卷需为空；PITR 到更早时刻加 `--type=time --target="…"` —— 被清理过的行会回来，交由下一次保留清扫再清掉）。
4. 启动 postgres：`docker compose up -d postgres` —— WAL 自动重放到归档末端。恢复出的集群经 `restore_command` 拉取这段 WAL —— 它由 pgBackRest 写进 `postgresql.auto.conf` —— 因此需要 compose 服务本就带着的 `pgbackrest.conf` 挂载与 B2 凭据。
5. 验证（`/api/v1/ready`、抽查行数），IP 变了则改 DNS/CDN 指向。
6. 立即做一次新的全量 —— 这为后续事故重置 RPO 时钟。

<a id="failure-modes"></a>

## 故障模式

- **`backup.py check` 报往返检查失败** —— B2 不可达或凭据损坏；盯 `pg_wal` 增长（检查在 128 段 / 2 GB 绊线触发），在 40 GB 磁盘填满前修复：未归档的段无法回收，磁盘满会停掉写路径。
- **新鲜度探测失败（26 小时无备份）** —— 每夜备份死了或从没跑过；从 `docker compose logs postgres` 读 `backup.py` 的输出，用 `docker compose exec --user postgres postgres pgbackrest --stanza=markpost info` 看仓库里有什么。
- **Healthchecks 检查超时未到且没有 `/fail`** —— 容器里的 crond 没在跑，或镜像过期。`docker compose exec postgres ps -o pid,user,args` 必须列出一个 root 所有的 `crond` 进程，`docker compose images postgres` 显示的标签必须与部署渲染进 `docker-compose.yml` 的一致。
