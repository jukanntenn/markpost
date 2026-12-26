# 备份与恢复

[English](backup.md) | 中文

markpost 灾难恢复备份的运维指南：pgBackRest WAL 归档到 Backblaze B2，每夜的备份与检查在 postgres 容器内运行。设计见[WAL 归档 RFC](../.agents/rfcs/implemented/architecture/2026-07-09-wal-archival-disaster-recovery.zh.md)；任务归属见[定时任务 RFC](../.agents/rfcs/implemented/architecture/2026-12-16-scheduled-jobs-ownership.zh.md)。档位覆盖 **staging 与生产** —— staging 彩排生产形态 —— 各自对着自己的桶，在该环境的 vault 定义 `b2_repo_key_id` 时激活。dev 不跑备份。

## 弹性态势

- **单实例。** 一台 VPS 跑 markpost 容器与一个兄弟 Postgres —— 没有副本、没有共享缓存。内存态（渲染缓存、限流桶）是进程本地的，重启时重建。
- **归档档位由部署供给，按环境激活。** 写入 `b2_repo_key_id` 后，部署把 postgres 换成归档镜像、施加归档 GUC，并渲染 B2 仓库配置；没有它则省略该档位。
- **备份不可变且被观测。** B2 桶开启版本化，上传密钥没有删除能力，每夜检查验证归档往返、新鲜度与 `pg_wal` 增长，并上报 Healthchecks。不做逻辑转储是一项已拒绝的决策；恢复演练机制被推迟。
- **读路径在源站死亡后存活。** 边缘缓存的文章在源站宕机时仍可读至其 1 小时 TTL；只有写路径与未缓存读取需要等待。数据是受保留管理的临时内容（默认 7 天，可按用户覆盖；VIP 保留可配置）。

## 恢复矩阵

| 故障                    | 恢复                                                                                              |
| ----------------------- | ------------------------------------------------------------------------------------------------- |
| VPS 崩溃（可重启）      | 重启；RPO = 0                                                                                     |
| VPS 销毁 / 主机数据丢失 | 新 VPS，从对象存储恢复；RPO ≤ 5 分钟（`archive_timeout=300` WAL 尾巴）；3 Mbps 下 RTO ~30–45 分钟 |
| Postgres 数据文件损坏   | PITR 到损坏之前；`repo1-retention-full=2` 保留早于它的全量，直到存在两个更新的全量                |
| 意外 `DELETE`           | PITR 到删除之前；被清理的行会回来，随后清扫再次清理                                               |
| Cloudflare 故障         | 已有文章仍可从边缘读取；Cloudflare 恢复后写路径恢复                                               |
| 对象存储故障（罕见）    | 新备份停滞；已有备份完好；B2 自身多副本；`pg_wal` 增长绊线告警                                    |

<a id="b2-provisioning"></a>

## B2 供给（每环境一次，首次激活前）

1. 建桶 —— `markpost-backups`（生产）或 `markpost-backups-staging`（staging）—— 并**开启版本化**。
2. 建限定该桶的应用密钥，能力 `writeFiles`、`readFiles`、`listFiles`，**不给 `deleteFiles`**。
3. 为 `markpost/`（pgBackRest 仓库）前缀加一条生命周期规则：`repo1-retention-full=2` 管理保留；非当前版本 30 天过期兜底。
4. 把密钥对写入 vault（见 [vault 小节](#vault-variables)）并部署。

<a id="vault-variables"></a>

## Vault 变量

每环境一对 —— 下面是生产；staging 同法写入 `group_vars/staging/vault.yml`、用该桶的键：

```sh
python3 scripts/vault.py set production b2_repo_key_id b2_repo_app_key
```

每夜任务在环境 vault 写入 `healthchecks_ping_key` 且 `group_vars/all.yml` 设置 `healthchecks_ping_url` 时报到 Healthchecks —— 每个环境都能按名访问的 ping 端点 `https://hc.lan.bytehome.fun/ping/`。没有这把键，任务照跑但不上报，只有 `docker compose logs postgres` 能看到结果。这两个检查住在 Healthchecks 项目 `markpost` 里，服务 staging 与生产，按 slug 经管理 API 创建（`POST /api/v3/checks/`，用项目的读写密钥与 `unique: ["slug"]`，同一请求原地更新）；保留清扫的检查见 [monitoring.zh.md](monitoring.zh.md#scheduled-jobs)。每次用 `/start` 打开、以成功 ping 或带任务输出的 `/fail` 收尾（送不出的 ping 只记日志、绝不让任务失败），所以检查超时未到本身就是告警。设置：

| Slug                          | 计划（cron，UTC） | Grace  |
| ----------------------------- | ----------------- | ------ |
| `markpost-<env>-backup`       | `45 4 * * *`      | 2 小时 |
| `markpost-<env>-backup-check` | `30 5 * * *`      | 1 小时 |

<a id="activation"></a>

## 首次激活（安全顺序）

部署会施加归档 GUC（`archive_mode=on` 需要的重启正是一次容器重建）。随后初始化 stanza 并立即做首次全量 —— 没有基础备份的 WAL 不可用：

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

<a id="disaster-recovery"></a>

## 灾难恢复手册

1. 开通替代 VPS 并部署（vault 带 B2 凭据，归档档位随之就位）。
2. 动数据目录前先停 postgres：`docker compose stop postgres`。
3. 恢复最新备份集：`docker compose run --rm --entrypoint pgbackrest postgres --stanza=markpost restore`（`pgdata` 需为空；PITR 加 `--type=time --target="…"`）。
4. 启动 postgres：`docker compose up -d postgres`；WAL 经 `restore_command`（pgBackRest 写进 `postgresql.auto.conf`）重放到归档末端，需要 compose 服务本就带着的 `pgbackrest.conf` 挂载与 B2 凭据。
5. 验证（`/api/v1/ready`、抽查行数），IP 变了则改 DNS/CDN 指向。
6. 立即做一次新的全量 —— 这会重置 RPO 时钟。

<a id="failure-modes"></a>

## 故障模式

- **往返检查失败（`backup.py check`）** —— B2 不可达或凭据损坏；盯 `pg_wal` 增长（128 段 / 2 GB 绊线触发），在 40 GB 磁盘填满前修复：未归档的段无法回收，磁盘满会停掉写路径。
- **新鲜度探测失败（26 小时无备份）** —— 每夜备份死了或从没跑过；查 `docker compose logs postgres` 里 `backup.py` 的输出，用 `docker compose exec --user postgres postgres pgbackrest --stanza=markpost info` 看仓库。
- **Healthchecks 检查超时未到且没有 `/fail`** —— 容器里的 crond 没在跑，或镜像过期。`docker compose exec postgres ps -o pid,user,args` 必须列出一个 root 所有的 `crond`；`docker compose images postgres` 显示的标签必须与部署渲染的一致。
