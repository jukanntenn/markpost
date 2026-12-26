# RFC: Availability monitoring via uptime-kuma

Status: implemented

English | [中文](2026-08-30-availability-monitoring.zh.md)

## Problem

markpost had no external failure detection. Docker healthchecks only influence local restarts; the CDN keeps serving cached pages while the origin is down; a single Cloudflare vantage point cannot distinguish an edge failure from an origin failure; and the liveness-only `/api/v1/health` stays green while Postgres is down — the write path would fail for users before anything visible to the operator turned red. Outages were discovered manually.

## Decision

Availability monitoring is layered across three vantage points, operated by a self-hosted uptime-kuma instance probing dev, staging and production:

- `GET /api/v1/ready` is a readiness endpoint: a driver-level database round trip answering `200 {"status":"ready"}` or `503 {"status":"unavailable"}`, registered outside every rate limiter next to `/health`. Liveness `/health` is unchanged and remains what the Docker healthcheck polls — a dead database must mark the service unready, not kill the container.
- The monitor inventory, notification channels (Feishu alone since [observability wiring by name](2026-12-26-observability-wiring-by-name.md)), alert policy (60 s interval, 3 retries, ~4 minutes to page, recovery notices on, repeat reminders off, certificate/domain expiry at 7/14/21 days), and the triage table live in [`docs/monitoring.md`](../../../../docs/monitoring.md).
- The server pushes its own heartbeat: `markpost serve` probes the container's Caddy at `/api/v1/ready` every 60 s and pushes the verdict to kuma's push endpoint, so kuma sees the origin's own view past Cloudflare, and push silence covers process and host death. The push URL is a vault secret (`kuma_heartbeat_url`), rendered into `[heartbeat].kuma_url` only when that variable exists — [the scheduled-jobs decision](../architecture/2026-12-16-scheduled-jobs-ownership.md).

## Alternatives considered

- **Black-box monitoring only, no app changes.** Rejected because `/health` is liveness-only: with Postgres down every external probe stays green while the write path fails. The readiness endpoint is the root fix; without it the monitoring stack cannot see the database at all.
- **Scripted kuma configuration via the socket.io API** (e.g. the third-party `uptime-kuma-api` Python library). Rejected: a new dependency plus 2.x compatibility risk to configure six monitors once; the runbook carries exact field values instead, and kuma-side changes are rare. The reconfiguration of 2026-12-26 went through the API's events with a throwaway client of the standard library and added no dependency ([observability wiring by name](2026-12-26-observability-wiring-by-name.md)).
- **A systemd timer for the heartbeat.** Rejected in favor of supervisor: the production host already runs supervisor for several services, one supervision system per host is enough, and supervisor's `autorestart` recovers a crashed loop without extra timer unit semantics.
- **Direct database and container monitors** (kuma's `postgres`/`docker` types). Rejected: production Postgres is reachable only over its Unix-socket volume and Docker is not exposed off-host, so the external vantage cannot reach either; readiness covers database fitness without widening the attack surface.
- **Maintenance windows covering deploys.** Rejected: the ~4-minute retry threshold already absorbs deploy-time container swaps, and a window can silence a genuine fault that lands during one.

## Consequences

Bought: origin, database, edge-path, and whole-host failures each surface within ~4 minutes, and the triage table tells them apart from which monitors are red. Cost: a vault secret that must be rotated if leaked (its holder can forge up-beats), and kuma itself becomes load-bearing — its outage means silence, not false alarms. Verification: the readiness contract is covered by `ready_test.go` (both verdicts); after a deploy with the vault variable set, the app log carries `recurring jobs started` with `heartbeat_kuma=true` and kuma receives beats ([the scheduled-jobs decision](../architecture/2026-12-16-scheduled-jobs-ownership.md)). The kuma-side setup (monitors, channels, vaulting the push URL) is operational follow-up sequenced by the runbook's setup order.
