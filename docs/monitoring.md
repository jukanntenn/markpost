# Availability Monitoring

English | [中文](monitoring.zh.md)

markpost's availability is monitored by a self-hosted [uptime-kuma](https://github.com/louislam/uptime-kuma) instance probing dev, staging and production, plus a reverse heartbeat pushed by each app's own server process; Healthchecks watches the scheduled jobs; a Beszel agent on the origin (deployed and owned by the external devops ops repo) reports host and container metrics to an off-site hub; Grafana on the observability server owns application, business, and telemetry-pipeline alerts. Alerts reach Feishu: kuma through its own webhook, Grafana through the mailrise gateway. This runbook owns the monitor inventory, naming standard, notification setup, alert ownership boundaries, and the heartbeat's deploy/remove procedures.

<a id="probe-model"></a>

## Probe model

A single URL cannot watch a CDN-fronted origin: edge-cached pages stay green while the origin is down, and an origin-only probe cannot see the edge path users actually traverse. The monitor set therefore spans three vantage points:

| Vantage                                 | What it sees                                                                                                                      | Carried by                            |
| --------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------- |
| Edge path (kuma → public URL)           | The full user path: DNS, Cloudflare, gateway, container, static export                                                            | Homepage monitors                     |
| Origin probe (kuma → uncached endpoint) | The Go process and, via `/api/v1/ready`, the database — `/api/v1/*` carries `no-store`, so these requests always reach the origin | Readiness monitors                    |
| Reverse heartbeat (app host → kuma)     | The app container's own local verdict, bypassing Cloudflare entirely; silence means the server or its host is dead                | Push monitor + the server's heartbeat |

Endpoint semantics (`/health` liveness vs `/ready` readiness) live in [`api-schema.md`](../specs/backend/api-schema.md); both are exempt from rate limiting ([`rate-limiting.md`](../specs/backend/rate-limiting.md)). The CDN behavior that motivates the layering is specified in [`caching.md`](../specs/backend/caching.md) and [`cloudflare.md`](../specs/backend/cloudflare.md).

<a id="monitors"></a>

## Monitors

**Naming standard** ([the wiring-by-name RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.md)): monitors are grouped under three kuma group monitors — `markpost · dev`, `markpost · staging` and `markpost · production` — so every environment carries the identical shape. Leaf monitors follow `markpost · <env> · <object> (<layer>)` and carry three tags: `env:dev` / `env:staging` / `env:production`, `service:markpost`, and `layer:edge|origin|push`. The sidebar's Tags filter and the per-group layout both key off this.

Common settings for every monitor: Heartbeat Interval `60`, Retries `3`, Retry Interval `60`, the Feishu channel attached ([Notification channels](#notification-channels)), no maintenance windows (the retry threshold absorbs deploy restarts; a window would silence real faults), and repeat reminders off (`resend_interval` `0`: an outage notifies once and its recovery closes it). Push monitors set retries explicitly: heartbeats `2`.

| Group                 | Monitor                                 | Type                 | Target / key fields                                                                                                               |
| --------------------- | --------------------------------------- | -------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| markpost · dev        | markpost · dev · homepage (edge)        | HTTP(s)              | URL `https://markpost-dev.lan.bytehome.fun/`, accepted status codes `200-299`                                                     |
| markpost · dev        | markpost · dev · origin readiness       | HTTP(s) - Json Query | URL `https://markpost-dev.lan.bytehome.fun/api/v1/ready`; Json Query `status` == `ready`                                          |
| markpost · dev        | markpost · dev · host heartbeat (push)  | Push                 | Interval `120`, Retries `2`; push URL is a secret held in the ansible vault (see [Heartbeat](#heartbeat))                         |
| markpost · staging    | markpost · stg · homepage (edge)        | HTTP(s)              | URL `https://markpost.lan.bytehome.fun/`, accepted status codes `200-299`                                                         |
| markpost · staging    | markpost · stg · origin readiness       | HTTP(s) - Json Query | URL `https://markpost.lan.bytehome.fun/api/v1/ready`; Json Query `status` == `ready`                                              |
| markpost · staging    | markpost · stg · host heartbeat (push)  | Push                 | Interval `120`, Retries `2`, as on every environment                                                                              |
| markpost · production | markpost · prod · homepage (edge)       | HTTP(s)              | URL `https://markpost.cc/`, accepted status codes `200-299`; enable certificate- and domain-expiry notification for `markpost.cc` |
| markpost · production | markpost · prod · origin readiness      | HTTP(s) - Json Query | URL `https://markpost.cc/api/v1/ready`; Json Query `status`, operator `==`, expected value `ready`                                |
| markpost · production | markpost · prod · host heartbeat (push) | Push                 | Interval `120`, Retries `2`; push URL is a secret held in the ansible vault (see [Heartbeat](#heartbeat))                         |

**Push URL contract**: vaulted push URLs are the **bare** endpoint with no query suffix — `https://uptime-kuma.lan.bytehome.fun/api/push/<token>` for every environment, reached from the LAN and from the EasyTier mesh alike ([the wiring-by-name RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.md)). The server appends `?status=up|down&msg=…`. A URL that already carries a `?status=…` suffix (the form kuma's UI shows for copy-paste) produces duplicate parameters and kuma reads the status as "not up" — every genuine push would mark the monitor down.

Certificate- and domain-expiry notifications fire at kuma's global thresholds (default remaining days 7/14/21). On dev and staging every probe goes through the LAN entry, so a failure of the entry takes homepage and readiness down together while the heartbeat — reported from inside the container — stays green.

<a id="notification-channels"></a>

## Notification channels

| Channel | kuma setup                                                           |
| ------- | -------------------------------------------------------------------- |
| Feishu  | Notification Type `Feishu`; Webhook URL = a Feishu group-bot webhook |

Every markpost monitor carries this one channel: one event, one card. The instance's `Email (mailrise)` channel is attached to none of them — kuma sends to every channel a monitor carries, active or not, and a mailrise route ends in the same Feishu chat as a second card ([the wiring-by-name RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.md)).

<a id="alert-ownership"></a>

## Alert ownership

One fault, one owner — the four systems must not double-page:

| Layer                      | Owner                               | Signals                                                             |
| -------------------------- | ----------------------------------- | ------------------------------------------------------------------- |
| Edge / origin availability | kuma                                | Homepage, origin readiness, heartbeat, certificate/domain expiry    |
| Host resources             | beszel — external ops (devops repo) | Disk, memory, CPU, agent down                                       |
| App / business / pipeline  | Grafana                             | RED signals, delivery backlog, error-log rate, telemetry no-data    |
| Scheduled jobs             | Healthchecks                        | Retention sweep, nightly backup, or the backup check late or failed |

markpost's alert rules and dashboards live in this repo under `devops/ansible/files/grafana/` and are pushed to the platform — owned by the external devops repo on hs1, a different machine than the deploy targets — by the standalone playbook [`grafana-tenant.yml`](../devops/ansible/grafana-tenant.yml) (`ansible-playbook devops/ansible/grafana-tenant.yml`), env-independent and idempotent (unchanged files are no-op copies). markpost ships rules only: where an alert goes — the contact point and the notification policy — is the platform's, the same for every project, and is not in this repo. The playbook holds no Grafana login; before the first byte reaches the platform it proves the files statically ([`scripts/check_grafana_files.py`](../scripts/check_grafana_files.py)) — the layout, the keys Grafana reads, and the queries themselves: every metric a query names held against the backend's inventory, [`docs/metrics.md`](metrics.md), `service.name` pinned in every query, every logs query of a type its plugin reads — and by starting a throwaway Grafana of the platform's own image on them. The rules cover dev, staging and production alike — the same rules at the same severity; dev is out of one selector only, the CDN rule's, because it has no Cloudflare. Rule inventory (thresholds are starting points; tune after two weeks of baselines):

| Rule                                                     | Condition                                                     | For    | Severity                     |
| -------------------------------------------------------- | ------------------------------------------------------------- | ------ | ---------------------------- |
| HTTP 5xx ratio above 5% / 20%                            | 5xx share of request rate (5m)                                | 5m/2m  | warning/critical             |
| HTTP p95 latency above 1s                                | `histogram_quantile(0.95, …)`                                 | 10m    | warning                      |
| Request rate collapsed                                   | 10m rate < 20% of the hour-ago baseline                       | 10m    | critical                     |
| Delivery backlog above 100 / growing 50+ per 15m         | `markpost.delivery.pending`                                   | 10m/0m | warning (leading indicators) |
| Delivery / CDN purge failures (CDN: staging, production) | failure-counter rate > 0                                      | 15m    | warning                      |
| Telemetry gap (dev, staging, production)                 | no `go.goroutine.count` for 10m — the pipeline itself is down | 0m     | critical                     |
| ERROR log rate above 10 per 5m                           | ERROR records per service, from the log store                 | 5m     | warning                      |

Every query pins `service.name`: the store is shared, and another project's series carry the same environment label values. Why, and what the rules gave up, is in [the tenant contract](../.agents/rfcs/implemented/process/2026-12-06-grafana-tenant-contract.md).

<a id="alert-policy"></a>

## Alert policy (kuma)

- A monitor pages only after ~4 minutes of consecutive failure (interval 60 s × retries 3); transient edge jitter and deploy-time container swaps stay silent.
- Recovery notifications are on: the down→up transition always notifies.
- Repeat reminders are off (single-operator service; the recovery notice closes the loop).
- Certificate and domain expiry notify at 7/14/21 remaining days.

<a id="heartbeat"></a>

## Heartbeat (every environment)

The server pushes its own verdict: every 60 s it probes `http://127.0.0.1:<caddy_port>/api/v1/ready` — the container's own Caddy, so the probe covers Caddy → Go → database — and pushes the result to kuma's push endpoint. The knobs are `[heartbeat]` in config.toml (`url`, `interval`, `kuma_url`); the push URL is vaulted. kuma marks the monitor down when a `down` verdict arrives (app-level failure, including database trouble) or when pushes stop (process or host death). A failed probe in the first interval after start is not pushed, so Caddy's own startup cannot register as an outage. Every environment runs the same wiring ([the wiring-by-name RFC](../.agents/rfcs/implemented/process/2026-12-26-observability-wiring-by-name.md); the in-process shape is [the scheduled-jobs RFC](../.agents/rfcs/implemented/architecture/2026-12-16-scheduled-jobs-ownership.md)).

[`deploy.yml`](../devops/ansible/deploy.yml) templates `kuma_url` only when the env's vault variable `kuma_heartbeat_url` is defined, so the setup order is:

1. In kuma, add the env's heartbeat monitor under the env's group — Push, interval 120, retries 2 — and copy its bare push URL; anyone holding it can forge up-beats, so treat it as a secret. Add it paused: kuma refuses every push to a paused monitor, and a resumed monitor with no beat reads as down once its retries run out; a push arriving before that turns it up without a notification.
2. Vault it: `python3 scripts/vault.py set <env> kuma_heartbeat_url` (paste the push URL at the hidden prompt)
3. Deploy: `ansible-playbook devops/ansible/deploy.yml -e target=<env> --ask-become-pass` — the server starts pushing as soon as it listens; the pushes are refused while the monitor is paused.
4. Resume the monitor; a push lands within a minute. Verify: the app log (`<app_path>/data/logs/app.jsonl`, root-owned on staging and production) carries `recurring jobs started` with `heartbeat_kuma=true`, and kuma receives beats.

To turn the heartbeat off, delete the vault variable and deploy.

<a id="scheduled-jobs"></a>

## Scheduled jobs (Healthchecks)

The server's retention sweep reports to the Healthchecks check `markpost-<env>-retention` (cron `15 4 * * *`, UTC, grace 1 h): each sweep opens it with `/start` and closes it with a success ping carrying the deletion counts or with `/fail`. The nightly backup jobs in the postgres container report the same way to two checks of their own ([docs/backup.md](backup.md)). Every check lives in one Healthchecks project, `markpost`, where the notification channels are attached. The ping URLs are built from `healthchecks_ping_url` in `group_vars/all.yml` and the vaulted `healthchecks_ping_key`; without the key every job still runs, unreported, and the deploy refuses to start when the key is vaulted without the URL (ending in `/ping/`).

<a id="host-metrics"></a>

## Host metrics (Beszel)

The monitors above answer _whether_; the Beszel agent answers _why_ — host and per-container resource history with threshold alerts on a self-hosted hub on the observability server. The agent on the origin is deployed and owned by the devops ops repo (`ansible/beszel.yml`), which manages `~/docker/beszel-agent` in place. Design records: [host-metrics MRFC](../.agents/rfcs/implemented/process/2026-08-31-host-metrics-monitoring-beszel.md), [topology MRFC](../.agents/rfcs/implemented/process/2026-08-31-beszel-deployment-topology.md), and the WebSocket wiring in [the agent-token MRFC](../.agents/rfcs/implemented/process/2026-10-02-beszel-agent-websocket-token.md).

<a id="alert-triage"></a>

## Alert triage

| Red monitors                           | Meaning                                                                                               | First action                                                                                                           |
| -------------------------------------- | ----------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| user path + readiness + heartbeat      | Total origin outage                                                                                   | SSH to the app host; `docker compose ps`, container logs                                                               |
| user path + readiness, heartbeat green | Entry path failure — Cloudflare on production, the LAN reverse proxy on dev and staging; origin alive | Cloudflare dashboard, or the reverse proxy's host; origin is fine                                                      |
| user path only                         | Static export or CDN cache issue                                                                      | Compare `/` vs `/api/v1/ready` by curl; check the release                                                              |
| readiness (503) + heartbeat `down`     | Database failure                                                                                      | `docker compose logs postgres`; disk space                                                                             |
| heartbeat only                         | The server's heartbeat, or kuma reachability                                                          | Search the app log for `heartbeat push failed`; check the push URL in config.toml                                      |
| telemetry gap (Grafana, per env)       | App alive but telemetry path broken                                                                   | Collector reachability from the env; `docker logs otelcol` on the observability server                                 |
| ERROR log rate (Grafana)               | One service is logging errors                                                                         | Read its records on the HTTP dashboard's ERROR log rate panel, then the container log                                  |
| Beszel agent offline (via Feishu)      | origin alive but agent/route/hub trouble                                                              | `docker compose -f ~/docker/beszel-agent/docker-compose.yml ps` — the devops ops repo owns the agent; hub reachability |

**Telemetry producer tokens.** markpost's side of that pipeline is its three bearer-token lines in the collector's shared token file on hs1 — [`otelcol-tokens.yml`](../devops/ansible/otelcol-tokens.yml) writes all three env lines idempotently in one run (`ansible-playbook devops/ansible/otelcol-tokens.yml`; green and skipped until every env's `otel_otlp_token` is vaulted). The collector hot-reloads the file, so no restart is involved. Rotation = update the vault value (`python3 scripts/vault.py set <env> otel_otlp_token`), then re-run the playbook.
