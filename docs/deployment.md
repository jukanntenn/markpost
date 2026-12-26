# Deployment & Operations Guide

English | [中文](deployment.zh.md)

> **Frozen.** This multi-environment guide is kept as a reference snapshot; production Cloudflare deployment lives in [`deployment-cloudflare.md`](deployment-cloudflare.md) and is maintained there.

This document covers the full lifecycle of markpost across all environments: local acceptance, dev, staging, and production. Every environment runs the same artifact: a single image shipping a Caddy + Go composite supervised by s6-overlay, with no separate Node server.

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

Caddy serves the Next.js static export (`/app/frontend`) directly and reverse-proxies `/api/v1/*`, `/static/*`, `/swagger/*`, `/mpk-*`, `/p-*` to the Go backend on `127.0.0.1:7330`. Postgres is reached over a shared `postgres-socket` named volume (Unix socket).

### Internal ports (identical everywhere)

| Component  | Port   | Published?                                |
| ---------- | ------ | ----------------------------------------- |
| Go backend | `7330` | No (Caddy proxies to it)                  |
| Caddy      | `2053` | Yes (host port varies per env)            |
| Postgres   | `5432` | No (Unix socket, container-internal only) |

### Host ports (per environment)

The container always listens on 2053; the host port it is mapped to varies:

| Environment       | Host port → container | Notes                                                           |
| ----------------- | --------------------- | --------------------------------------------------------------- |
| e2e / acceptance  | `2053:2053`           | Local verification                                              |
| dev (fn)          | `8089:2053`           | Fixed for backward compat                                       |
| staging (oect)    | `8089:2053`           | Fixed for backward compat                                       |
| production (ttyo) | `2053:2053`           | Behind Cloudflare (edge port 443 → origin 2053 via Origin Rule) |

In production, visitors connect to Cloudflare on the standard HTTPS port 443 (`https://markpost.cc`). Cloudflare then reaches the origin on 2053 (the origin's host port), set via an Origin Rule — see §4.1. The 443 port is never involved on the origin side.

## TLS strategy

| Environment      | TLS profile | Mechanism                                                                                                                              |
| ---------------- | ----------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| e2e / acceptance | `internal`  | Caddy `tls internal` (internal CA, generated at first start)                                                                           |
| dev / staging    | `http`      | `auto_https off`, plain HTTP                                                                                                           |
| production       | `http`      | Container plain HTTP, published loopback-only (`127.0.0.1:8080:2053`); TLS terminates on the host Caddy gateway (Cloudflare Origin CA) |

---

## 1. Local acceptance verification

The acceptance compose (`docker/docker-compose.local.yml`) mirrors the production topology (Caddy + Go + Postgres over Unix socket) but builds from local source and uses Caddy's internal CA for self-signed TLS. It stores **no persistent data** — like the e2e suite, the app data dir and Postgres data live entirely in the ephemeral containers.

```bash
# From the repo root:
docker compose -f docker/docker-compose.local.yml up -d --build

# Verify (self-signed cert, so -k):
curl -k https://localhost:2053/api/v1/health

# Tear down (no named data volumes to worry about):
docker compose -f docker/docker-compose.local.yml down -v
```

The config is read from `docker/config.local.toml` (gitignored, per-developer).

## 2. Dev (fn @ 192.168.5.200)

Remote fast-iteration environment. Self-hosted, no Cloudflare. The container serves plain HTTP on the published port (`tls_profile: http`); TLS terminates at the LAN reverse proxy (nginx-proxy-manager) that serves `https://markpost-dev.lan.bytehome.fun` — the address `public_url` names — while the published port keeps answering on the LAN. Existing data (489 posts, 1 user, 1 channel) is preserved in the named `pgdata` volume.

### Deploy / update

```bash
# Build & push the rolling main tag from the current workspace (default
# tag, default registry), then deploy:
python3 docker/build.py --push
ansible-playbook devops/ansible/deploy.yml          # dev (fn) is the default target
```

The playbook ends with a post-deploy verification (see §5): it polls `/api/v1/health` through the public URL and checks `/api/v1/version` against the deploying checkout's `git describe --tags --always` output — a mismatch means the container is still running the old image.

### Schema updates

Schema changes are versioned SQL migrations embedded in the binary (`backend/internal/infra/migrations/`). The deploy playbook starts Postgres, runs the `migrate` subcommand (`postgres → migrate → app`), and only then starts the app — `infra.New` itself never migrates. Data in the `pgdata` volume is untouched by forward migrations.

---

## 3. Staging (oect @ 192.168.5.50)

Staging mirrors the production topology (Postgres via Unix socket) without Cloudflare. The container serves plain HTTP on the published port (`tls_profile: http`); TLS terminates at the LAN reverse proxy (nginx-proxy-manager) that serves `https://markpost.lan.bytehome.fun` — the address `public_url` names, reachable from the LAN and through EasyTier. It is the promotion gate for production: it runs a pinned Docker Hub release rather than a floating tag, so the artifact validated here is byte-identical to the one production will run.

### Deploy / update

1. Bump `markpost_version` in `devops/ansible/group_vars/staging/vars.yml` (Docker Hub tag format, no leading `v`), and `expected_version` to the matching `v`-prefixed git tag the binary reports at `/api/v1/version`:

   ```bash
   # one-off override without editing vars:
   ansible-playbook devops/ansible/deploy.yml -e target=staging -e markpost_version=0.2.1
   ```

2. Deploy:

   ```bash
   ansible-playbook devops/ansible/deploy.yml -e target=staging
   ```

The playbook renders the compose file and `config.toml` (Unix-socket Postgres DSN), pulls the pinned image, runs migrations, and verifies health + version through the public URL (see §5). There is no rollback safety net and no downtime constraint for staging: on failure, diagnose, fix, and redeploy.

---

## 4. Production (ttyo @ 43.133.160.29) — greenfield

Production is a fresh VPS behind Cloudflare. This section covers the one-time setup (VPS prep, Cloudflare config, Origin CA cert) and the recurring deploy.

### 4.1 One-time Cloudflare setup

Perform these in the Cloudflare dashboard for the `markpost.cc` zone:

1. **DNS record:** Create an A record `markpost.cc` → `<VPS public IP>`, **Proxied** (orange cloud). This hides the origin IP and enables CDN/WAF/DDoS.

2. **SSL/TLS mode:** Set to **Full (strict)**. This requires an origin cert (next step) and validates it, preventing MITM on the CF↔origin leg.

3. **Origin CA certificate:** Go to SSL/TLS → Origin Server → Create Certificate.
   - Key type: RSA (2048) or ECC.
   - Hostnames: `markpost.cc, *.markpost.cc` (or just `markpost.cc`).
   - Validity: 15 years (or as desired).
   - Copy the **certificate** (save as `origin.pem`) and the **private key** (`origin.key`).

4. **Origin Rule (destination port rewrite):** Go to Rules → Origin Rules → Create rule. Cloudflare connects to the origin on port 443 by default, but the origin's Caddy listens on 2053 (the origin's host port). Add a rule to rewrite the destination port:
   - **If:** `Hostname` `equals` `markpost.cc`
   - **Then:** `Destination port` `Rewrite to` `2053`
   - This is available on the Free plan (10 rules).

> **Caching note:** Cloudflare caches based on the visitor-facing edge port (443, the standard HTTPS port users hit), not the origin port. `_next/static/*` assets are edge-cached by default and do not re-hit the origin on every request. The origin port (2053) is irrelevant to cache decisions because the cache lookup happens at the edge before the origin connect.

### 4.2 One-time VPS preparation

```bash
ssh alice@43.133.160.29 << 'EOF'
# Install Docker if not present (Docker Engine + Compose plugin).
# Create the certs directory and place the Origin CA cert + key:
mkdir -p ~/docker/markpost/certs
# (Transfer origin.pem and origin.key into ~/docker/markpost/certs/ — out of band,
#  e.g. scp from your workstation. The key must stay private.)
chmod 600 ~/docker/markpost/certs/origin.key
chmod 644 ~/docker/markpost/certs/origin.pem
EOF
```

**Firewall — restrict origin to Cloudflare IPs:** Allow inbound TCP 2053 only from Cloudflare's published CIDR ranges. This prevents direct connections to the origin if its IP leaks. Fetch the current ranges from `https://www.cloudflare.com/ips/` (IPv4 + IPv6).

Example with ufw (adapt to your firewall):

```bash
# Reset and allow SSH + Cloudflare only on 2053.
ufw default deny incoming
ufw allow 22/tcp                          # SSH (consider restricting to your IP)
# IPv4
for ip in $(curl -s https://www.cloudflare.com/ips-v4); do ufw allow from "$ip" to any port 2053 proto tcp; done
# IPv6
for ip in $(curl -s https://www.cloudflare.com/ips-v6); do ufw allow from "$ip" to any port 2053 proto tcp; done
ufw enable
```

Also sync the Cloudflare CIDRs into `group_vars/production/vars.yml`'s `cloudflare_cidrs` variable (space-separated) so Caddy's `trusted_proxies` only trusts Cloudflare.

### 4.3 Production secrets

Secrets are per-variable `!vault` blocks in `group_vars/production/vault.yml`, each encrypted with the avpm keyring identity `markpost-prod` (declared in the root `ansible.cfg`). Add or rotate a value with (plaintext via stdin):

```bash
printf '%s' '<the-secret>' | ansible-vault encrypt_string \
    --vault-id markpost-prod@~/.local/bin/avpm-client \
    --stdin-name <name> >> devops/ansible/group_vars/production/vault.yml
```

Required keys: `jwt_access_signing_key`, `jwt_refresh_signing_key`, `admin_password`, `db_password`. Optional: `github_client_id`, `github_client_secret`, `cloudflare_api_token`.

### 4.4 Deploy to production

Production runs a **pinned Docker Hub release** published by the `docker-publish.yml` workflow on `v*` git tags (see §7), not a locally built image. Bump `markpost_version` in `group_vars/production/vars.yml` after staging has validated the same version, then:

```bash
ansible-playbook devops/ansible/deploy.yml -e target=production
```

The playbook creates the directory structure, renders the three config files, pulls + recreates the containers (postgres → migrate → app), and verifies the deployment through Cloudflare (health + version).

### 4.5 Verify production

```bash
# Through Cloudflare (what users see):
curl -f https://markpost.cc/api/v1/health

# Direct to origin (should work only from a Cloudflare IP after firewall setup):
curl -f --resolve markpost.cc:2053:43.133.160.29 \
    --cacert <(echo) https://markpost.cc:2053/api/v1/health 2>/dev/null || true
```

---

## 5. Ansible playbook reference

Run from the repo root — the root `ansible.cfg` supplies the inventory and the avpm vault identities, so no `-i` / `--vault-password-file` flags are needed. The environment is chosen with `-e target=<env>`; **dev is the default**, so the bare command deploys fn (the crashable dogfood environment).

### Directory layout (unified)

```
ansible.cfg                     # root: inventory + avpm vault_identity_list
devops/ansible/
  hosts.yml                    # dev/staging/production groups
  deploy.yml                   # single playbook (default target: dev)
  group_vars/
    all.yml                    # shared: app_name, ports, paths
    dev.yml                    # dev: rolling internal-registry main tag
    dev/vault.yml              # dev secrets (per-variable !vault, avpm markpost-dev)
    staging.yml                # staging: pinned Docker Hub release
    staging/vault.yml          # staging secrets (avpm markpost-staging)
    production.yml             # production: pinned release, origin TLS, CF CIDRs
    production/vault.yml       # production secrets (avpm markpost-prod)
  host_vars/
    fn.yml / oect.yml / ttyo.yml
  templates/
    docker-compose.yml.j2      # single, conditional archival tier + host port
    config.toml.j2             # single, full section set
    Caddyfile.plain            # wrapper importing the baked core, plain HTTP (dev + staging)
    Caddyfile.production.j2    # wrapper importing the baked core; XFF-aware backend + CDN cache variant (production)
    markpost.caddy.j2          # host Caddy gateway site block (production)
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
| `debug`            | `true`                                                   | `false`                                   | `false`                                    |
| `cloudflare_cidrs` | _(unset)_                                                | _(unset)_                                 | CF CIDR list                               |

staging and production pin the same version (`markpost_version` in their group_vars): staging is the promotion gate, so the artifact validated there must be byte-identical to what production runs.

### Post-deploy health check

The playbook's final task runs `scripts/check_deploy.py` from the controller:

1. Polls `{public_url}/api/v1/health` until `{"status": "ok"}` (5s interval, 120s timeout) — through the path real visitors use (the LAN reverse proxy for dev and staging, Cloudflare edge for production), so a broken port/Caddy/edge path fails the deploy even though the container itself is healthy. The controller must therefore resolve and reach the environment's `public_url`; staging's is LAN-only.
2. Compares `{public_url}/api/v1/version` against the expected version: the deploying checkout's `git describe --tags --always` output for dev (`main`-tag deploys), or the pinned git tag for staging/production. This catches a container that is up but still running the previous image.

On failure, check `docker compose logs markpost` on the host. There is no automatic rollback — migrations have usually already run by the time the app is up, so the recovery path is fix-forward and redeploy.

---

## 6. Operational tasks

### Reset a user's password

```bash
# On the target host, in the app dir:
docker compose exec markpost markpost -c /app/config.toml \
    reset-password -u <username>
```

The server runs both prune passes daily on `[retention].schedule` in config.toml (04:15 UTC by default) and reports the outcome to Healthchecks when `[retention].healthchecks_url` is set ([docs/monitoring.md](monitoring.md#scheduled-jobs)). The two commands below run the same passes on demand:

### Prune expired posts

```bash
docker compose exec markpost markpost -c /app/config.toml \
    prune-expired-posts --dry-run   # check first, then omit --dry-run
```

### Prune old delivery history

```bash
docker compose exec markpost markpost -c /app/config.toml \
    prune-delivery-history
```

### Sync Cloudflare CIDRs

When Cloudflare updates their IP ranges, update two places:

1. The VPS firewall (re-run the ufw loop above).
2. `devops/ansible/group_vars/production/vars.yml` → `cloudflare_cidrs` (space-separated), then redeploy production.

### View logs

```bash
docker compose logs -f markpost    # Caddy + Go (s6 merges both to stdout)
```

---

## 7. Image tag semantics

| Tag          | Registry             | Points at                                              | Moved by                               |
| ------------ | -------------------- | ------------------------------------------------------ | -------------------------------------- |
| `main`       | `192.168.5.200:5001` | whatever `docker/build.py` last built from a workspace | local `python3 docker/build.py --push` |
| `X.Y.Z`      | Docker Hub           | git tag `vX.Y.Z` (stable release)                      | `docker-publish.yml` on tag push       |
| `X.Y.Z-rc.N` | Docker Hub           | git tag `vX.Y.Z-rc.N` (prerelease)                     | `docker-publish.yml` on tag push       |
| `latest`     | Docker Hub           | the newest **stable** release (never a prerelease)     | `docker-publish.yml`, stable only      |

- Git tags follow SemVer 2.0.0: `v0.1.3` stable, `v0.1.3-rc.1` prerelease (the hyphen is required — `v0.1.3rc1` is invalid semver and breaks every semver-aware tool). Docker tags strip the leading `v`.
- A release is stable iff the git tag matches `^v\d+\.\d+\.\d+$` exactly — one rule, shared verbatim by `docker-publish.yml` (latest gating) and `release.yml` (prerelease / make_latest flags).
- Docker Hub tags published before the format switch (`v0.1.0` … `v0.2.0-rc.3`, with the `v`) remain as-is; new releases use the no-`v` form.
- `main` never leaves the internal registry, and CI never builds it — it is purely the local-build rolling tag that dev (fn) tracks.
- Local builds (`docker/build.py`) produce a single-platform image for the build host (amd64); multi-architecture manifests come only from the release workflow, which builds each platform natively (amd64 on x86 runners, arm64 on the GitHub arm runner) and merges manifests — no emulation, no registry cache.
