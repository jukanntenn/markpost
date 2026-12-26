# Deployment & Operations Guide

English | [中文](deployment.zh.md)

markpost's lifecycle across environments: local acceptance, dev, staging, and production. Every environment runs one artifact: a single image shipping a Caddy + Go composite supervised by s6-overlay. Production's Cloudflare setup, secrets, and verification live in [`deployment-cloudflare.md`](deployment-cloudflare.md).

## Architecture

Every environment shares one topology:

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

Caddy serves the Next.js static export (`/app/frontend`) and reverse-proxies `/api/v1/*`, `/static/*`, `/swagger/*`, `/mpk-*`, `/p-*` to the Go backend on `127.0.0.1:7330`. Postgres is reached over the shared `postgres-socket` named volume (Unix socket).

### Internal ports (identical everywhere)

| Component  | Port   | Published?                       |
| ---------- | ------ | -------------------------------- |
| Go backend | `7330` | No (Caddy proxies)               |
| Caddy      | `2053` | Yes (host port varies)           |
| Postgres   | `5432` | No (Unix socket, container only) |

### Host ports (per environment)

The container always listens on 2053; the host port varies:

| Environment       | Host port → container | Notes                                                   |
| ----------------- | --------------------- | ------------------------------------------------------- |
| e2e / acceptance  | `2053:2053`           | Local                                                   |
| dev (fn)          | `8089:2053`           | Fixed                                                   |
| staging (oect)    | `8089:2053`           | Fixed                                                   |
| production (ttyo) | `127.0.0.1:8080:2053` | Loopback-only; host Caddy gateway proxies `markpost.cc` |

## TLS strategy

| Environment      | TLS profile | Mechanism                                                                                                         |
| ---------------- | ----------- | ----------------------------------------------------------------------------------------------------------------- |
| e2e / acceptance | `internal`  | Caddy `tls internal` (internal CA)                                                                                |
| dev / staging    | `http`      | `auto_https off`, plain HTTP; TLS terminated by the LAN reverse proxy (nginx-proxy-manager)                       |
| production       | `http`      | Container plain HTTP, loopback-only (`127.0.0.1:8080:2053`); TLS on the host Caddy gateway (Cloudflare Origin CA) |

---

## 1. Local acceptance verification

The acceptance compose (`docker/docker-compose.local.yml`) mirrors the production topology (Caddy + Go + Postgres over Unix socket), builds from local source and uses Caddy's internal CA for self-signed TLS. It stores **no persistent data**: app and Postgres data live in ephemeral containers.

```bash
# From the repo root:
docker compose -f docker/docker-compose.local.yml up -d --build
curl -k https://localhost:2053/api/v1/health
docker compose -f docker/docker-compose.local.yml down -v
```

The config is read from `docker/config.local.toml` (gitignored, per-developer).

## 2. Dev (fn @ 192.168.5.200)

Remote fast-iteration environment. Self-hosted, no Cloudflare. The container serves plain HTTP on the published port (`tls_profile: http`); TLS terminates at the LAN reverse proxy (nginx-proxy-manager) that serves `https://markpost-dev.lan.bytehome.fun` — the address `public_url` names — while the published port keeps answering on the LAN. Data lives in the named `pgdata` volume.

### Deploy / update

```bash
python3 docker/build.py --push                 # rolling main tag
ansible-playbook devops/ansible/deploy.yml     # dev (fn) is the default target
```

The playbook ends with a post-deploy verification (see §5): it polls `/api/v1/health` through the public URL and compares `/api/v1/version` with the checkout's `git describe --tags --always` output — a mismatch means a stale image.

### Schema updates

Schema changes are versioned SQL migrations embedded in the binary (`backend/internal/infra/migrations/`). The playbook starts Postgres, runs the `migrate` subcommand (`postgres → migrate → app`), then starts the app — `infra.New` itself never migrates. Forward migrations leave `pgdata` untouched.

---

## 3. Staging (oect @ 192.168.5.50)

Staging mirrors the production topology (Postgres via Unix socket) without Cloudflare: plain HTTP (`tls_profile: http`), TLS terminated by the LAN reverse proxy (nginx-proxy-manager) serving `https://markpost.lan.bytehome.fun` — the `public_url`, reachable from the LAN and through EasyTier. As the promotion gate it runs a pinned Docker Hub release, not a floating tag, so the artifact validated here is byte-identical to production's.

### Deploy / update

1. Bump `markpost_version` in `devops/ansible/group_vars/staging/vars.yml` (Docker Hub tag, no leading `v`) and `expected_version` to the matching `v`-prefixed git tag reported at `/api/v1/version`:

   ```bash
   # one-off override without editing vars:
   ansible-playbook devops/ansible/deploy.yml -e target=staging -e markpost_version=0.2.1
   ```

2. Deploy:

   ```bash
   ansible-playbook devops/ansible/deploy.yml -e target=staging
   ```

The playbook renders compose and `config.toml` (Unix-socket DSN), pulls the pinned image, runs migrations, and verifies health + version through the public URL (see §5). Staging has no rollback and no downtime constraint: diagnose, fix, redeploy.

---

## 4. Production (ttyo @ 43.133.160.29)

Production is a VPS origin behind Cloudflare (Free plan) running a **pinned Docker Hub release** published by `docker-publish.yml` on `v*` tags (see §7). After staging validates the version, bump `markpost_version` in `group_vars/production/vars.yml` and deploy:

```bash
ansible-playbook devops/ansible/deploy.yml -e target=production --ask-become-pass
```

One-time Cloudflare dashboard setup, origin VPS prep, secrets, deploy, and verification live in [`deployment-cloudflare.md`](deployment-cloudflare.md).

---

## 5. Ansible playbook reference

Run from the repo root: `ansible.cfg` supplies the inventory and avpm vault identities, so no `-i` / `--vault-password-file` flags are needed. Choose the environment with `-e target=<env>`; **dev is the default** (fn).

### Directory layout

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

### Commands

```bash
ansible-playbook devops/ansible/deploy.yml                    # dev (fn)
ansible-playbook devops/ansible/deploy.yml -e target=staging
ansible-playbook devops/ansible/deploy.yml -e target=production
```

### Environment variable matrix

| Variable           | dev                                                      | staging                                   | production                                 |
| ------------------ | -------------------------------------------------------- | ----------------------------------------- | ------------------------------------------ |
| `image`            | `192.168.5.200:5001/markpost:main`                       | `jukanntenn/markpost:<pinned>`            | `jukanntenn/markpost:<pinned>`             |
| `expected_version` | `git describe --tags --always` of the deploying checkout | `<pinned git tag>`                        | `<pinned git tag>`                         |
| `host_port`        | `8089`                                                   | `8089`                                    | `8080`                                     |
| `tls_profile`      | `http` (LAN reverse proxy terminates TLS)                | `http` (LAN reverse proxy terminates TLS) | `http` (host Caddy gateway terminates TLS) |
| `public_url`       | `https://markpost-dev.lan.bytehome.fun`                  | `https://markpost.lan.bytehome.fun`       | `https://markpost.cc`                      |
| `cloudflare_cidrs` | _(unset)_                                                | _(unset)_                                 | CF CIDR list                               |

### Post-deploy health check

The playbook's final task runs `scripts/check_deploy.py` from the controller:

1. Polls `{public_url}/api/v1/health` until `{"status": "ok"}` (5s interval, 120s timeout) through the visitor path (the LAN reverse proxy for dev and staging, Cloudflare edge for production), so a broken port, Caddy, or edge path fails the deploy even when the container is healthy; the controller must reach `public_url` (LAN-only for staging).
2. Compares `{public_url}/api/v1/version` with the expected version (dev: the checkout's `git describe --tags --always` output; staging and production: the pinned tag), catching a container that is up but still on the old image.

On failure, check `docker compose logs markpost` on the host. There is no automatic rollback — migrations have usually run by then — so recovery is fix-forward: redeploy.

---

## 6. Operational tasks

### Reset a user's password

```bash
# On the host, in the app dir:
docker compose exec markpost markpost -c /app/config.toml \
    reset-password -u <username>
```

### Prune passes

Both prune passes run daily on `[retention].schedule` (04:15 UTC default) and report to Healthchecks when `[retention].healthchecks_url` is set ([monitoring.md](monitoring.md#scheduled-jobs)); run on demand:

```bash
docker compose exec markpost markpost -c /app/config.toml \
    prune-expired-posts --dry-run   # check first, then omit --dry-run
```

```bash
docker compose exec markpost markpost -c /app/config.toml \
    prune-delivery-history
```

### Sync Cloudflare CIDRs

When Cloudflare updates its IP ranges, refresh the host firewall and `cloudflare_cidrs` in `devops/ansible/group_vars/production/vars.yml`, then redeploy ([deployment-cloudflare.md](deployment-cloudflare.md#recurring-cloudflare-cidr-resync)).

### View logs

```bash
docker compose logs -f markpost    # Caddy + Go
```

---

## 7. Image tag semantics

| Tag          | Registry             | Points at                                      | Moved by                               |
| ------------ | -------------------- | ---------------------------------------------- | -------------------------------------- |
| `main`       | `192.168.5.200:5001` | last local build from a workspace              | local `python3 docker/build.py --push` |
| `X.Y.Z`      | Docker Hub           | git tag `vX.Y.Z` (stable)                      | `docker-publish.yml` on tag push       |
| `X.Y.Z-rc.N` | Docker Hub           | git tag `vX.Y.Z-rc.N` (prerelease)             | `docker-publish.yml` on tag push       |
| `latest`     | Docker Hub           | newest **stable** release (never a prerelease) | `docker-publish.yml`, stable only      |

- Git tags follow SemVer 2.0.0: `v0.1.3` stable, `v0.1.3-rc.1` prerelease (hyphen required); Docker tags strip the leading `v`.
- A release is stable iff the git tag matches `^v\d+\.\d+\.\d+$` — one rule shared by `docker-publish.yml` and `release.yml`.
- `main` never leaves the internal registry and CI never builds it — it is the local-build rolling tag dev (fn) tracks.
- Local builds (`docker/build.py`) produce a single-platform (amd64) image; multi-arch manifests come only from the release workflow, which builds each platform natively and merges them — no emulation, no registry cache.
