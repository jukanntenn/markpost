# RFC: Observability wiring by name on the EasyTier mesh

Status: implemented

English | [中文](2026-12-26-observability-wiring-by-name.zh.md)

Partially supersedes [the observability wiring overhaul](2026-10-04-observability-wiring-overhaul.md) — its decisions on where the collector and kuma are reached, and the kuma inventory — which stays, cross-linked; and extends [staging's canonical URL](2026-12-24-staging-canonical-url-lan-entry.md) to dev.

## Problem

Three findings, one cause.

**Every address was a special case.** The overhaul chose each endpoint by where its producer sat: dev and staging reached the collector over its LAN unicast address (`http://192.168.5.57:4318`), production over a public ingress; kuma's push URL was kuma's LAN address for one environment and a public route for another; Healthchecks' pings went to a port on the staging host so that a ping would "depend on neither the reverse proxy nor the certificate". dev's canonical URL was a literal IP and port. Each value was right for its day and wrong the day production joined the EasyTier mesh, 2026-12-25: the mesh gives every host one route to every service, and a name under `*.lan.bytehome.fun` — the reverse proxy's entry, its wildcard certificate in every image's trust store — resolves the same from the LAN and from the mesh.

**The alert inventory lagged the topology.** kuma still probed staging's homepage at the retired public name and had been red since the edge went; production's heartbeat carried `resend_interval` 2 on a 120 s interval, so it re-sent "Down" every four minutes while its beats were pointed at a route that no longer existed; two `db backup (push)` monitors, their feeders deleted with the host cron jobs, stayed red; the staging group was paused; dev had no heartbeat. Healthchecks held no project.

**Production was a release behind.** It ran 0.2.0-rc.7 while staging had validated rc.8.

## Decision

**A service is named, never numbered.** Every environment reaches the observability platform through the reverse proxy's entry under `*.lan.bytehome.fun`: the OTLP collector at `https://otlp.lan.bytehome.fun` (one proxy host to `192.168.5.57:4318`, the wildcard certificate), Healthchecks at `https://hc.lan.bytehome.fun/ping/` ([`group_vars/all.yml`](../../../../devops/ansible/group_vars/all.yml)), kuma at `https://uptime-kuma.lan.bytehome.fun/api/push/<token>` (each environment's vault). dev, staging and production carry the same values. This supersedes the overhaul's decisions 2 and 3: the mesh made the per-producer form meaningless. dev's canonical URL is its LAN entry too, `https://markpost-dev.lan.bytehome.fun`, by staging's reasoning; the published port keeps serving.

**kuma carries three environments in one shape.** Three group monitors — `markpost · dev`, `markpost · staging`, `markpost · production` — each with a homepage, an origin readiness and a host heartbeat monitor, every target a name: `https://markpost.cc` for production, the LAN entries for the others. Certificate- and domain-expiry notification sits on production's homepage monitor alone. Repeat reminders are off on every markpost monitor (`resend_interval` 0): an outage notifies once, and its recovery closes it. The two `db backup (push)` monitors are deleted, and the instance's `Email (mailrise)` channel is detached from every markpost monitor, each of which carries the Feishu channel alone. The inventory is the runbook's [monitor table](../../../../docs/monitoring.md#monitors).

**Healthchecks holds one project, `markpost`.** Seven checks by slug: `markpost-<env>-retention` for each environment (cron `15 4 * * *`, grace 1 h) and, for staging and production, `markpost-<env>-backup` (`45 4 * * *`, 2 h) and `markpost-<env>-backup-check` (`30 5 * * *`, 1 h) — the schedules [the shipped images run](../architecture/2026-12-16-scheduled-jobs-ownership.md). The ping key is vaulted per environment; the notification channels are the project's.

**Production is pinned to 0.2.0-rc.8**, the version staging validated.

### Operating the inventory

kuma's management API is its socket.io event set; the reconfiguration went through it — `login`, `editMonitor`, `add`, `addMonitorTag`, `deleteMonitor`, `resumeMonitor` — and not by hand. Three of its habits matter to a script: a session must wait for the server's `loginRequired` before it sends `login`, since the handlers are attached after the first `info` push; a push monitor's token is minted by the client and sent with the monitor; and `editMonitor` restarts a running monitor only while it and its parent group are active — an edit made under a paused group changes the stored row and leaves the running object on its old target, and the read-back shows the row, so it is the beats that prove an edit. A tag created while the instance runs reaches its Prometheus label set only after a restart — the set is fixed at start, and until then every beat of a monitor carrying the tag logs an error — so the instance was restarted once for `env:dev`. Healthchecks' checks went through its management API by slug (`unique: ["slug"]`), so the same request re-applies. Neither tool's state lives in this repository: this record and the runbook's tables are the inventory.

## Verification

- `otlp.lan.bytehome.fun` serves the wildcard certificate; a token-less `POST /v1/metrics` through it answers the collector's own 401, the same as its port directly.
- kuma reads back the runbook's table: nine leaf monitors under three groups, `resend_interval` 0 on each, the two legacy monitors gone.
- Healthchecks lists the seven checks; `/start` and a success ping on `markpost-dev-retention` through `https://hc.lan.bytehome.fun/ping/<key>/…` answer 200.
- The beats agree with the rows: the staging homepage, probing a retired name for a day after its row was edited under a paused group, has answered 200 since its monitor was restarted; after the instance's one restart its log carries no label error.
- The containers trust the wildcard certificate: an HTTPS request to `hc.lan.bytehome.fun` succeeds from the markpost and the postgres containers of all three hosts, production's over the mesh.
- All three environments run the wiring: dev on `v0.2.0-rc.8-12-g78d1a7b`, built from this branch and pulled from the dev registry, staging and production on `0.2.0-rc.8`. On every host the rendered `config.toml` and compose file name `otlp.lan`, `hc.lan` and `uptime-kuma.lan`; the application log opens with `recurring jobs started` under `heartbeat_kuma=true` and `retention_healthchecks=true`; `go.goroutine.count` samples under a minute old stand in the store for `markpost-dev`, `markpost-staging` and `markpost`, which returned the production telemetry-gap rule to Normal; and each dashboard's environment picker offers dev, staging and production.
- kuma's three groups read "All children up and running": production's heartbeat, down since 2026-12-25, took its first beat a minute after the release, and dev's first accepted beat raised no notification. On production the release retired the host cron entries, their scripts and the heartbeat supervisor program; crond in the archival container carries the two backup jobs.
- Every check in Healthchecks has a run behind it: the 04:15 UTC retention sweep of dev, staging and production closed its check over the names, and one run by hand of each backup job on staging and production — the first inside their archival containers — did the same; the newest production backup is `20261201-204514F_20261226-041536I`.

## Alternatives considered

**Keep the LAN unicast addresses for what sits on the LAN.** Lost: an address book with one kind of entry per network position, rewritten each time a host moves — which is what the mesh had just done to every value. A name costs one proxy hop and reads the same on every host.

**Pause the legacy backup monitors instead of deleting them.** A paused monitor is still inventory: in the list, in its group's count, and in every reading of what is red, with nothing that will ever feed it again.

**Keep repeat reminders on the heartbeat.** The runbook's policy has always been one notification per outage; the value on production's monitor was a leftover that turned a stale push URL into a card every four minutes.

**Keep the mailrise channel as a fallback.** Lost: it was disabled on the instance and failing every send — `Connection closed unexpectedly`, after a 300 s stall that held the notifying monitor's next beat — and kuma delivers to every channel a monitor carries, active or not; delivering, mailrise would have turned the mail into a second card in the same Feishu chat. A fallback goes somewhere other than the primary.

**Give dev a heartbeat only.** Homepage and readiness cost two more probes and make dev the shape of the environments it rehearses for; a promotion rehearses monitoring only if dev is monitored the same way.

**Wait on the names until the registry and the mailrise relay are named too.** Both are the devops repository's to change, and a registry by name needs TLS first; the observability path did not need to wait for them.

## Consequences

Bought: one value per service for every environment; the false reds gone — staging's homepage at a dead name, two orphaned backup monitors, four-minute "Down" repeats on production's heartbeat; production on the release staging validated.

What it costs and leaves open:

- **The reverse proxy is on the alert path.** With it down, pings stop and checks go late, beats stop and heartbeats go down, exports stop and the telemetry-gap rules fire — while every service is healthy. That is the price of one entry per service; the proxy's own health is the devops repository's to watch.
- **Behind the LAN entry the server sees the proxy, not the visitor.** Measured: the container's Caddy, which trusts no proxy in the plain profile, hands Go a single `X-Forwarded-For` holding the proxy hop's own address — `192.168.5.50` on dev, the compose network's gateway on staging — so the IP-keyed rate limiters and the audit entries share one address among all visitors of an environment's LAN entry. Staging has been in this state since its LAN entry. Recovery is a trusted-proxy hop in the plain profile with a matching `trusted_proxies` per environment, under the [rate-limiting spec](../../../../specs/backend/rate-limiting.md)'s trust model: a follow-up of its own.
- **dev's OAuth callback moved.** Its GitHub OAuth application must register `https://markpost-dev.lan.bytehome.fun/auth/callback`.
- **Two addresses remain, both the devops repository's.** dev's image registry (`192.168.5.200:5001`) and the mailrise relay's dev address (`192.168.5.200:8089`).
