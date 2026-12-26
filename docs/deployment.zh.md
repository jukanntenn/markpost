# 部署与运维指南

[English](deployment.md) | 中文

markpost 跨环境的生命周期：本地验收、dev、staging 与 production。所有环境运行同一产物：单个镜像内置 s6-overlay 监管的 Caddy + Go 组合。生产环境的 Cloudflare 配置、密钥与验证见 [`deployment-cloudflare.zh.md`](deployment-cloudflare.zh.md)。

## 架构

所有环境共享同一拓扑：

```
           ┌─────────────────────────────────────────────────────┐
           │ markpost container (s6-overlay)                     │
           │                                                     │
  :2053 ─▶ │  Caddy :2053  ──reverse_proxy──▶  Go backend :7330  │
           │                                                     │
           └──────────────────────────┬──────────────────────────┘
                                      │ Unix socket (/var/run/postgresql)
                                      ▼
           ┌─────────────────────────────────────────────────────┐
           │ postgres container (postgres:17-alpine)             │
           └─────────────────────────────────────────────────────┘
```

Caddy 直接服务 Next.js 静态导出（`/app/frontend`），并把 `/api/v1/*`、`/static/*`、`/swagger/*`、`/mpk-*`、`/p-*` 反向代理到 `127.0.0.1:7330` 的 Go 后端。Postgres 经共享的 `postgres-socket` 具名卷（Unix socket）访问。

### 内部端口（各环境一致）

| 组件     | 端口   | 是否发布                     |
| -------- | ------ | ---------------------------- |
| Go 后端  | `7330` | 否（Caddy 代理）             |
| Caddy    | `2053` | 是（宿主端口随环境而异）     |
| Postgres | `5432` | 否（仅 Unix socket，容器内） |

### 宿主端口（随环境而异）

容器始终监听 2053；宿主端口因环境而异：

| 环境              | 宿主端口 → 容器       | 说明                                             |
| ----------------- | --------------------- | ------------------------------------------------ |
| e2e / acceptance  | `2053:2053`           | 本地                                             |
| dev (fn)          | `8089:2053`           | 固定                                             |
| staging (oect)    | `8089:2053`           | 固定                                             |
| production (ttyo) | `127.0.0.1:8080:2053` | 仅回环；宿主 Caddy 网关把 `markpost.cc` 代理到它 |

## TLS 策略

| 环境             | TLS profile | 机制                                                                                              |
| ---------------- | ----------- | ------------------------------------------------------------------------------------------------- |
| e2e / acceptance | `internal`  | Caddy `tls internal`（内部 CA）                                                                   |
| dev / staging    | `http`      | `auto_https off`，纯 HTTP；TLS 由局域网反向代理（nginx-proxy-manager）终结                        |
| production       | `http`      | 容器明文 HTTP，仅回环（`127.0.0.1:8080:2053`）；TLS 终结于宿主 Caddy 网关（Cloudflare Origin CA） |

---

## 1. 本地验收

验收 compose（`docker/docker-compose.local.yml`）镜像生产拓扑（Caddy + Go + Postgres 经 Unix socket），从本地源码构建并使用 Caddy 内部 CA 做自签 TLS。它**不持久化任何数据**：应用数据与 Postgres 数据都在临时容器里。

```bash
# From the repo root:
docker compose -f docker/docker-compose.local.yml up -d --build
curl -k https://localhost:2053/api/v1/health
docker compose -f docker/docker-compose.local.yml down -v
```

配置读取自 `docker/config.local.toml`（gitignored，按开发者各持）。

## 2. Dev（fn @ 192.168.5.200）

远程快速迭代环境。自托管，无 Cloudflare。容器在发布端口上提供纯 HTTP（`tls_profile: http`）；TLS 由局域网反向代理（nginx-proxy-manager）终结，提供 `https://markpost-dev.lan.bytehome.fun` —— 即 `public_url` —— 发布端口在局域网内照常应答。数据保存在具名 `pgdata` 卷中。

### 部署 / 更新

```bash
python3 docker/build.py --push                 # rolling main tag
ansible-playbook devops/ansible/deploy.yml     # dev (fn) is the default target
```

playbook 以部署后验证收尾（见 §5）：它经公开 URL 轮询 `/api/v1/health`，并用 `/api/v1/version` 对照检出区的 `git describe --tags --always` 输出 —— 不匹配意味着镜像过期。

### Schema 更新

Schema 变更是内嵌于二进制的带版本 SQL 迁移（`backend/internal/infra/migrations/`）。playbook 先启动 Postgres，运行 `migrate` 子命令（`postgres → migrate → app`），然后才启动应用 —— `infra.New` 自身从不迁移。前向迁移不动 `pgdata` 中的数据。

---

## 3. Staging（oect @ 192.168.5.50）

Staging 镜像生产拓扑（Postgres 经 Unix socket），但没有 Cloudflare：纯 HTTP（`tls_profile: http`），TLS 由局域网反向代理（nginx-proxy-manager）终结并提供 `https://markpost.lan.bytehome.fun` —— 即 `public_url`，可从局域网及 EasyTier 访问。作为晋级闸门，它运行钉住的 Docker Hub release 而非浮动标签，因此在此验证的产物与生产运行的逐字节相同。

### 部署 / 更新

1. 在 `devops/ansible/group_vars/staging/vars.yml` 提升 `markpost_version`（Docker Hub 标签，无前导 `v`），并把 `expected_version` 提升为 `/api/v1/version` 报告的匹配带 `v` git 标签：

   ```bash
   # one-off override without editing vars:
   ansible-playbook devops/ansible/deploy.yml -e target=staging -e markpost_version=0.2.1
   ```

2. 部署：

   ```bash
   ansible-playbook devops/ansible/deploy.yml -e target=staging
   ```

playbook 渲染 compose 与 `config.toml`（Unix-socket DSN），拉取钉住的镜像，运行迁移，并经公开 URL 验证健康与版本（见 §5）。staging 没有回滚，也没有停机约束：诊断、修复、重新部署。

---

## 4. Production（ttyo @ 43.133.160.29）

生产是 Cloudflare（Free 套餐）之后的一台 VPS 源站，运行 `docker-publish.yml` 在 `v*` 标签上发布的**钉住的 Docker Hub release**（见 §7）。staging 验证同一版本后，在 `group_vars/production/vars.yml` 提升 `markpost_version` 并部署：

```bash
ansible-playbook devops/ansible/deploy.yml -e target=production --ask-become-pass
```

一次性的 Cloudflare 控制台配置、源站 VPS 准备、密钥、部署与验证见 [`deployment-cloudflare.zh.md`](deployment-cloudflare.zh.md)。

---

## 5. Ansible playbook 参考

从仓库根目录运行：`ansible.cfg` 提供 inventory 与 avpm vault 身份，无需 `-i` / `--vault-password-file` 旗标。用 `-e target=<env>` 选择环境；**dev 是默认**（fn）。

### 目录布局

```
ansible.cfg
devops/ansible/
  hosts.yml
  deploy.yml
  group_vars/
    all.yml
    dev.yml
    staging.yml
    production.yml
    dev/vault.yml              # avpm markpost-dev
    staging/vault.yml          # avpm markpost-staging
    production/vault.yml       # avpm markpost-prod
  host_vars/
    fn.yml / oect.yml / ttyo.yml
  templates/
    docker-compose.yml.j2
    config.toml.j2
    Caddyfile.plain
    Caddyfile.production.j2
    markpost.caddy.j2
```

### 命令

```bash
ansible-playbook devops/ansible/deploy.yml                    # dev (fn)
ansible-playbook devops/ansible/deploy.yml -e target=staging
ansible-playbook devops/ansible/deploy.yml -e target=production
```

### 环境变量矩阵

| 变量               | dev                                              | staging                             | production                        |
| ------------------ | ------------------------------------------------ | ----------------------------------- | --------------------------------- |
| `image`            | `192.168.5.200:5001/markpost:main`               | `jukanntenn/markpost:<pinned>`      | `jukanntenn/markpost:<pinned>`    |
| `expected_version` | 部署检出区的 `git describe --tags --always` 输出 | `<pinned git tag>`                  | `<pinned git tag>`                |
| `host_port`        | `8089`                                           | `8089`                              | `8080`                            |
| `tls_profile`      | `http`（局域网反向代理终结 TLS）                 | `http`（局域网反向代理终结 TLS）    | `http`（宿主 Caddy 网关终结 TLS） |
| `public_url`       | `https://markpost-dev.lan.bytehome.fun`          | `https://markpost.lan.bytehome.fun` | `https://markpost.cc`             |
| `cloudflare_cidrs` | _（未设）_                                       | _（未设）_                          | CF CIDR 列表                      |

### 部署后健康检查

playbook 的最终任务从控制机运行 `scripts/check_deploy.py`：

1. 经访客路径（dev 与 staging 走局域网反向代理，production 走 Cloudflare 边缘）轮询 `{public_url}/api/v1/health` 直到 `{"status": "ok"}`（5 秒间隔，120 秒超时），因此端口、Caddy 或边缘路径损坏都会让部署失败，即便容器本身健康；控制机必须能访问 `public_url`（staging 的仅限局域网）。
2. 将 `{public_url}/api/v1/version` 与期望版本比对（dev 用检出区的 `git describe --tags --always` 输出，staging 与 production 用钉住的标签），抓住容器已起但仍在跑旧镜像的情形。

失败时在宿主机查 `docker compose logs markpost`。没有自动回滚 —— 应用起来时迁移通常已经跑过 —— 恢复方式是向前修复：重新部署。

---

## 6. 运维任务

### 重置用户密码

```bash
# On the host, in the app dir:
docker compose exec markpost markpost -c /app/config.toml \
    reset-password -u <username>
```

### 清理任务

两轮清理每天按 `[retention].schedule`（默认 04:15 UTC）运行，并在设置了 `[retention].healthchecks_url` 时把结果报到 Healthchecks（[monitoring.zh.md](monitoring.zh.md#scheduled-jobs)）；按需运行：

```bash
docker compose exec markpost markpost -c /app/config.toml \
    prune-expired-posts --dry-run   # check first, then omit --dry-run
```

```bash
docker compose exec markpost markpost -c /app/config.toml \
    prune-delivery-history
```

### 同步 Cloudflare CIDR

Cloudflare 更新 IP 段时，刷新宿主机防火墙与 `devops/ansible/group_vars/production/vars.yml` 中的 `cloudflare_cidrs`，然后重新部署（[deployment-cloudflare.zh.md](deployment-cloudflare.zh.md#recurring-cloudflare-cidr-resync)）。

### 查看日志

```bash
docker compose logs -f markpost    # Caddy + Go
```

---

## 7. 镜像标签语义

| 标签         | registry             | 指向                                 | 由谁移动                              |
| ------------ | -------------------- | ------------------------------------ | ------------------------------------- |
| `main`       | `192.168.5.200:5001` | 工作区最近一次本地构建               | 本地 `python3 docker/build.py --push` |
| `X.Y.Z`      | Docker Hub           | git 标签 `vX.Y.Z`（稳定）            | `docker-publish.yml` 于标签推送       |
| `X.Y.Z-rc.N` | Docker Hub           | git 标签 `vX.Y.Z-rc.N`（预发布）     | `docker-publish.yml` 于标签推送       |
| `latest`     | Docker Hub           | 最新的**稳定** release（绝非预发布） | `docker-publish.yml`，仅稳定版        |

- Git 标签遵循 SemVer 2.0.0：`v0.1.3` 稳定、`v0.1.3-rc.1` 预发布（连字符必需）；Docker 标签去掉前导 `v`。
- 一个 release 稳定，当且仅当 git 标签匹配 `^v\d+\.\d+\.\d+$` —— 单一规则，由 `docker-publish.yml` 与 `release.yml` 共享。
- `main` 从不离开内部 registry，CI 也从不构建它 —— 它是 dev（fn）跟踪的本地构建滚动标签。
- 本地构建（`docker/build.py`）产出单平台（amd64）镜像；多架构 manifest（元数据清单）只出自 release 工作流，它原生构建每个平台再合并 —— 无模拟、无 registry 缓存。
