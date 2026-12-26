# Availability Monitoring

English | [中文](monitoring.zh.md)

markpost's availability is monitored by a self-hosted [uptime-kuma](https://github.com/louislam/uptime-kuma) instance probing dev, staging, and production, a reverse heartbeat each app pushes from its own server, Healthchecks (scheduled jobs), a Beszel agent on the origin (host/container metrics to an off-site hub), and Grafana (app, business, and telemetry-pipeline alerts). Alerts reach Feishu: kuma through its own webhook, Grafana through the mailrise gateway. This runbook owns the monitor inventory, naming, notification setup, alert ownership, and heartbeat procedures.

## Probe model

A single URL cannot watch a CDN-fronted origin: cached pages stay green with the origin down, and an origin-only probe misses the edge path. Three vantage points:

| Vantage                                 | What it sees                                                                                                         | Carried by                            |
| --------------------------------------- | -------------------------------------------------------------------------------------------------------------------- | ------------------------------------- |
| Edge path (kuma → public URL)           | Full user path: DNS, Cloudflare, gateway, container, static export                                                   | Homepage monitors                     |
| Origin probe (kuma → uncached endpoint) | The Go process and, via `/api/v1/ready`, the database — `/api/v1/*` carries `no-store`, so requests reach the origin | Readiness monitors                    |
| Reverse heartbeat (app host → kuma)     | The app container's own local verdict, bypassing Cloudflare; silence means the server or host is dead                | Push monitor + the server's heartbeat |

Endpoint semantics (`/health` vs `/ready`) live in [`api.md`](api.md); both are exempt from rate limiting ([`rate-limiting.md`](rate-limiting.md)). The CDN behavior behind the layering is in [`caching.md`](caching.md) and [`cloudflare.md`](cloudflare.md).

<a id="monitors"></a>

## Monitors

**Naming standard** ([the wiring-by-name RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.md)): monitors group under three kuma group monitors — `markpost · dev`, `markpost · staging` and `markpost · production` — so every environment carries the identical shape. Leaf monitors follow `markpost · <env> · <object> (<layer>)` with tags `env:dev`/`env:staging`/`env:production`, `service:markpost`, `layer:edge|origin|push`; the sidebar filter and per-group layout key off this.

Common settings: Heartbeat Interval `60`, Retries `3`, Retry Interval `60`, the Feishu channel attached ([Notification channels](#notification-channels)), no maintenance windows (the retry threshold absorbs deploy restarts; a window would silence real faults), and repeat reminders off (`resend_interval` `0`: an outage notifies once and its recovery closes it). Push monitors set retries explicitly: heartbeats `2`.

| Group                 | Monitor                      | Type                 | Target / key fields                                                             |
| --------------------- | ---------------------------- | -------------------- | ------------------------------------------------------------------------------- |
| markpost · dev        | dev · homepage (edge)        | HTTP(s)              | `https://markpost-dev.lan.bytehome.fun/`, status `200-299`                      |
| markpost · dev        | dev · origin readiness       | HTTP(s) - Json Query | `https://markpost-dev.lan.bytehome.fun/api/v1/ready`; query `status` == `ready` |
| markpost · dev        | dev · host heartbeat (push)  | Push                 | interval `120`, retries `2`; URL vaulted ([Heartbeat](#heartbeat))              |
| markpost · staging    | stg · homepage (edge)        | HTTP(s)              | `https://markpost.lan.bytehome.fun/`, status `200-299`                          |
| markpost · staging    | stg · origin readiness       | HTTP(s) - Json Query | `https://markpost.lan.bytehome.fun/api/v1/ready`; query `status` == `ready`     |
| markpost · staging    | stg · host heartbeat (push)  | Push                 | interval `120`, retries `2`, as on every environment                            |
| markpost · production | prod · homepage (edge)       | HTTP(s)              | `https://markpost.cc/`, status `200-299`; cert/domain expiry on                 |
| markpost · production | prod · origin readiness      | HTTP(s) - Json Query | `https://markpost.cc/api/v1/ready`; query `status` == `ready`                   |
| markpost · production | prod · host heartbeat (push) | Push                 | interval `120`, retries `2`; URL vaulted ([Heartbeat](#heartbeat))              |

**Push URL contract**: vaulted push URLs are the **bare** endpoint with no query suffix — `https://uptime-kuma.lan.bytehome.fun/api/push/<token>` for every environment, reached from the LAN and from the EasyTier mesh alike ([the wiring-by-name RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.md)). The server appends `?status=up|down&msg=…`. A URL already carrying `?status=…` (kuma's copy-paste form) produces duplicate parameters and kuma reads the status as "not up", so every genuine push marks the monitor down.

On dev and staging every probe goes through the LAN entry, so a failure of the entry takes homepage and readiness down together while the heartbeat — reported from inside the container — stays green.

<a id="notification-channels"></a>

## Notification channels

| Channel | kuma setup                                              |
| ------- | ------------------------------------------------------- |
| Feishu  | Type `Feishu`; Webhook URL = a Feishu group-bot webhook |

Every markpost monitor carries this one channel: one event, one card. The instance's `Email (mailrise)` channel is attached to none of them — kuma sends to every channel a monitor carries, active or not, and a mailrise route ends in the same Feishu chat as a second card ([the wiring-by-name RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.md)).

## Alert ownership

One fault, one owner — the four systems must not double-page:

| Layer                      | Owner                               | Signals                                                          |
| -------------------------- | ----------------------------------- | ---------------------------------------------------------------- |
| Edge / origin availability | kuma                                | Homepage, origin readiness, heartbeat, cert/domain expiry        |
| Host resources             | beszel — external ops (devops repo) | Disk, memory, CPU, agent down                                    |
| App / business / pipeline  | Grafana                             | RED signals, delivery backlog, error-log rate, telemetry no-data |
| Scheduled jobs             | Healthchecks                        | Retention sweep, nightly backup, or backup check late/failed     |

markpost's alert rules and dashboards live in `devops/ansible/files/grafana/`, pushed by the standalone playbook [`grafana-tenant.yml`](../devops/ansible/grafana-tenant.yml) (`ansible-playbook devops/ansible/grafana-tenant.yml`) — env-independent and idempotent. markpost ships rules only: the contact point and notification policy are the platform's, not in this repo. The playbook holds no Grafana login; before pushing it statically validates the files ([`scripts/check_grafana_files.py`](../scripts/check_grafana_files.py)) — layout, keys Grafana reads, and queries: every metric named against [`metrics.md`](metrics.md), `service.name` pinned in every query, every logs query of a type its plugin reads — and loads them in a throwaway Grafana of the platform image. Rules cover dev, staging, and production alike — the same rules at the same severity; dev is out of one selector only, the CDN rule's, because it has no Cloudflare. Thresholds are starting points; tune after two weeks:

| Rule                                                     | Condition                                                     | For    | Severity                     |
| -------------------------------------------------------- | ------------------------------------------------------------- | ------ | ---------------------------- |
| HTTP 5xx ratio > 5% / 20%                                | 5xx share of request rate (5m)                                | 5m/2m  | warning/critical             |
| HTTP p95 latency > 1s                                    | `histogram_quantile(0.95, …)`                                 | 10m    | warning                      |
| Request rate collapsed                                   | 10m rate < 20% of the hour-ago baseline                       | 10m    | critical                     |
| Delivery backlog > 100 / growing 50+ per 15m             | `markpost.delivery.pending`                                   | 10m/0m | warning (leading indicators) |
| Delivery / CDN purge failures (CDN: staging, production) | failure-counter rate > 0                                      | 15m    | warning                      |
| Telemetry gap (dev, staging, production)                 | no `go.goroutine.count` for 10m — the pipeline itself is down | 0m     | critical                     |
| ERROR log rate > 10 per 5m                               | ERROR records per service, from the log store                 | 5m     | warning                      |

Every query pins `service.name`: the store is shared, and another project's series carry the same environment label values. Why, and what the rules gave up, is in [the tenant contract](../.agents/rfcs/implemented/process/2026-12-06-grafana-tenant-contract.md).

## Alert policy (kuma)

- A monitor pages only after ~4 minutes of consecutive failure (interval 60 s × retries 3); transient edge jitter and deploy-time container swaps stay silent.
- Recovery notifications are on: the down→up transition always notifies.
- Repeat reminders are off (single-operator service; recovery notice closes the loop).
- Certificate and domain expiry notify at 7/14/21 remaining days.

<a id="heartbeat"></a>

## Heartbeat (every environment)

The server pushes its own verdict: every 60 s it probes `http://127.0.0.1:<caddy_port>/api/v1/ready` — its own Caddy (Caddy → Go → database) — and pushes the result to kuma. Knobs are `[heartbeat]` in config.toml (`url`, `interval`, `kuma_url`); the push URL is vaulted. kuma marks the monitor down on a `down` verdict (app-level failure, including the database) or when pushes stop (process or host death). Every environment runs the same wiring ([the wiring-by-name RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.md); the in-process shape is [the scheduled-jobs RFC](../.agents/rfcs/implemented/architecture/2026-12-16-scheduled-jobs-ownership.md)).

[`deploy.yml`](../devops/ansible/deploy.yml) templates `kuma_url` only when the env's vault variable `kuma_heartbeat_url` is defined, so the order is:

1. In kuma, add the env's heartbeat monitor under the env's group — Push, interval 120, retries 2 — and copy its bare push URL; anyone holding it can forge up-beats, so treat it as a secret. Add it paused: kuma refuses every push to a paused monitor, and a resumed monitor with no beat reads as down once its retries run out; a push arriving before that turns it up without a notification.
2. Vault it: `python3 scripts/vault.py set <env> kuma_heartbeat_url` (paste the push URL at the hidden prompt)
3. Deploy: `ansible-playbook devops/ansible/deploy.yml -e target=<env> --ask-become-pass` — the server starts pushing as soon as it listens; the pushes are refused while the monitor is paused.
4. Resume the monitor; a push lands within a minute. Verify: the app log (`<app_path>/data/logs/app.jsonl`, root-owned on staging and production) carries `recurring jobs started` with `heartbeat_kuma=true`, and kuma receives beats.

To turn the heartbeat off, delete the vault variable and deploy.

<a id="scheduled-jobs"></a>

## Scheduled jobs (Healthchecks)

The retention sweep reports to the Healthchecks check `markpost-<env>-retention` (cron `15 4 * * *`, UTC, grace 1 h): each sweep opens with `/start` and closes with a success ping (carrying deletion counts) or `/fail`. The postgres container's nightly backup jobs report the same way to two checks of their own ([backup.md](backup.md)). Every check lives in the one Healthchecks project `markpost`, where the notification channels are attached. Ping URLs are built from `healthchecks_ping_url` in `group_vars/all.yml` and the vaulted `healthchecks_ping_key`; without the key jobs run unreported, and the deploy refuses to start when the key is vaulted without a `/ping/`-ending URL.

## Host metrics (Beszel)

The monitors answer _whether_; the Beszel agent answers _why_ — host and per-container resource history with threshold alerts on a self-hosted hub. The origin agent is owned by the devops ops repo (`ansible/beszel.yml`), managing `~/docker/beszel-agent` in place. Design records: [host-metrics MRFC](../.agents/rfcs/implemented/process/2026-08-31-host-metrics-monitoring-beszel.md), [topology MRFC](../.agents/rfcs/implemented/process/2026-08-31-beszel-deployment-topology.md), and the WebSocket wiring in [the agent-token MRFC](../.agents/rfcs/implemented/process/2026-10-02-beszel-agent-websocket-token.md).

## Alert triage

| Red monitors                           | Meaning                                                                                               | First action                                                                                                           |
| -------------------------------------- | ----------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| user path + readiness + heartbeat      | Total origin outage                                                                                   | SSH to app host; `docker compose ps`, container logs                                                                   |
| user path + readiness, heartbeat green | Entry path failure — Cloudflare on production, the LAN reverse proxy on dev and staging; origin alive | Cloudflare dashboard, or the reverse proxy's host; origin is fine                                                      |
| user path only                         | Static export or CDN cache issue                                                                      | curl `/` vs `/api/v1/ready`; check the release                                                                         |
| readiness (503) + heartbeat `down`     | Database failure                                                                                      | `docker compose logs postgres`; check disk                                                                             |
| heartbeat only                         | Server heartbeat or kuma reachability                                                                 | grep app log for `heartbeat push failed`; check push URL in config.toml                                                |
| telemetry gap (Grafana, per env)       | App alive, telemetry path broken                                                                      | Collector reachability from env; `docker logs otelcol` on obs server                                                   |
| ERROR log rate (Grafana)               | One service is logging errors                                                                         | Read its records on the HTTP dashboard's ERROR log rate panel, then the container log                                  |
| Beszel agent offline (via Feishu)      | origin alive, agent/route/hub trouble                                                                 | `docker compose -f ~/docker/beszel-agent/docker-compose.yml ps` — the devops ops repo owns the agent; hub reachability |

**Telemetry producer tokens.** markpost's side is its three bearer-token lines in the collector's shared token file on hs1 — [`otelcol-tokens.yml`](../devops/ansible/otelcol-tokens.yml) writes all three env lines idempotently (`ansible-playbook devops/ansible/otelcol-tokens.yml`; skipped until every env's `otel_otlp_token` is vaulted). The collector hot-reloads the file, so no restart. Rotation = update the vault value (`python3 scripts/vault.py set <env> otel_otlp_token`), then re-run the playbook.
