# RFC: Scheduled jobs owned by the service and the database image

Status: proposed

English | [中文](2026-12-16-scheduled-jobs-ownership.zh.md)

Partially supersedes four records, each kept and cross-linked: the [WAL-archival disaster-recovery MRFC](../../implemented/architecture/2026-07-09-wal-archival-disaster-recovery.md) (the backup and the check move into the image; the dump and the drill go), the [per-user retention policy](../../implemented/feature/2026-08-31-per-user-history-retention-policy.md) (who schedules the sweep), and [availability monitoring](../../implemented/process/2026-08-30-availability-monitoring.md) with the [observability wiring overhaul](../../implemented/process/2026-10-04-observability-wiring-overhaul.md) (who produces the heartbeat, and where the job monitors live).

## Problem

markpost's recurring work runs on the deployment host, outside the images that ship the product. The playbook copies six scripts into the app directory and schedules them three ways: five host cron entries (the logical dump at 03:30, the retention sweep at 04:15, the pgBackRest backup at 04:45, its check at 05:30, a restore drill on day 2 at 05:00), a supervisor program for the heartbeat, and `backup.env` for the dump's vaulted credentials. Every job reaches the database from the host through `docker compose exec` or `run`. Three consequences follow:

1. **The host owns database work.** The cron user needs the docker socket; the dump needs `zstd` and `rclone` on the host, beside a container that already holds the database and the pgBackRest client; and each backup script re-derives the compose project, the service name, and the `--user postgres` rule on its own.
2. **The common failure is silence.** The sweep writes `prune-retention.log` and reports nowhere. The heartbeat's supervisor conf is installed with `become`, and the program never starts unless `supervisorctl reread && update` follows — the way production's heartbeat monitor once stayed silent ([observability wiring overhaul](../../implemented/process/2026-10-04-observability-wiring-overhaul.md)). The backup and the check push to two kuma "db backup (push)" monitors, one of which once read 0% uptime on a healthy chain because of a duplicated query parameter (same record).
3. **The image alone does not sweep.** Expiry runs only where the playbook runs: a self-hoster on the published image keeps every post and every delivery record until a cron job of their own prunes them. The daily logical dump is a third copy of data the full and incremental pgBackRest backups already hold, and the drill restores on the host into a throwaway data directory — more host state to keep correct.

## Proposal

1. **The server schedules its own jobs.** `markpost serve` starts a scheduler (`go-co-op/gocron/v2`, behind a new `backend/internal/jobs` package) that owns two recurring jobs in goroutines: it starts once the listener is bound and stops before the HTTP server drains. **Retention** is one cron entry, `15 4 * * *` in UTC — the hour the host cron had — running both prune passes in-process through the same predicates as `markpost prune-expired-posts` and `markpost prune-delivery-history`; per-user `retention_days` and the global value apply unchanged, and the sweep runs on schedule every day, whatever it will match. **The heartbeat** is one interval job, 60 s, probing the container-internal Caddy at `/api/v1/ready` and pushing `up` or `down` to the kuma push monitor; a beat counts as up only when the body says `ready`, and a failure in the first interval after start is not pushed, so Caddy's own startup cannot register as an outage.
2. **Scheduled jobs report to Healthchecks; availability stays with kuma.** The sweep, the backup, and the check each open their Healthchecks check with `/start` and close it with a success ping carrying the job's summary, or with `/fail` carrying the error. Both producers are fail-open: a ping that cannot be delivered is logged and never changes the job's result, which makes a check that goes late without a `/fail` the signal for a scheduler that is not running at all. The two kuma `db backup (push)` monitors and the vaulted `kuma_backup_url` retire; the kuma heartbeat monitor stays, fed by the server instead of supervisor.
3. **The postgres image owns its backup jobs.** `pgbackrest-backup.py` and `pgbackrest-check.py` become one repository file, `backup.py`, copied into `postgres-archival.Dockerfile` at build time; the image's own busybox `crond` runs it through `/etc/markpost/crontabs/postgres` at the hours it had, as the postgres user, beside PID 1 so that job output reaches `docker compose logs postgres`. The image tag names the content of the Dockerfile and `backup.py` (sha256, first twelve hex digits), so compose rebuilds exactly when a build input changes and a deploy that touches neither keeps the running postgres.
4. **The dump and the in-container drill are removed.** pgBackRest's full and incremental backups are the copies. The restore drill moves outside the container; its mechanism is an open follow-up (see Risks).
5. **The deploy cleans the host.** The playbook removes the five retired cron entries, the heartbeat's supervisor program, the retired scripts, `backup.env`, the drill directory, and `__pycache__`, and installs no host package and no supervisor program.

### Configuration

| Key | Default | Meaning |
| --- | --- | --- |
| `[retention].schedule` | `15 4 * * *` | Cron expression (UTC) for the sweep; `off` disables it. |
| `[retention].batch_size` | `1000` | Rows deleted per statement, as the on-demand commands take. |
| `[retention].healthchecks_url` | empty | Ping URL of the sweep's check; empty runs the sweep unreported. |
| `[heartbeat].url` | `http://127.0.0.1:2053/api/v1/ready` | Readiness endpoint probed each interval. |
| `[heartbeat].interval` | `60s` | Time between beats. |
| `[heartbeat].kuma_url` | empty | Bare kuma push endpoint; empty turns the heartbeat off. |

`off` exists because Viper's `AutomaticEnv` ignores an environment variable set to an empty string: an operator who sets `MARKPOST_RETENTION__SCHEDULE=""` would otherwise keep the default.

## Alternatives considered

- **A backend command driving the jobs through the Docker SDK, with the docker socket mounted into the app image.** Lost: the socket is root-equivalent on the host, and the command would still read the compose file to find the postgres service — the host coupling moved rather than removed, with the app image needing pgBackRest or `docker exec` to reach the database.
- **pgBackRest inside the app image, against a read-only mount of the data directory.** Lost on a measured fact: the app image is Alpine 3.21, whose pgBackRest 2.54.0 is built without zstd while the repository is compressed with zstd. A second image carrying the client would also have to track the postgres major version on its own.
- **A pgBackRest TLS server on a separate repository host.** Lost: a second service, certificates, and a config type to operate, for the sake of two nightly jobs that already sit beside the client in the postgres container.
- **supercronic as the scheduler inside the postgres image.** Lost: a downloaded binary to pin and verify beside a `crond` the image already has. What crond costs is written down instead: it loads root-owned crontab files only, runs each as the user it is named after, and keeps job output on the container's stdio only when `MAILTO=` is set.
- **robfig/cron alone, or a table-backed job queue such as River.** Lost: robfig/cron's last tagged release is v3.0.1 (2020) and offers neither overlap protection nor context-aware shutdown, while gocron v2 uses its parser and adds singleton mode (a slow sweep is rescheduled, never overlapped) and `ShutdownWithContext`; River and its kind need tables and a worker model for two fire-and-forget jobs.
- **Keeping the logical dump, taken from inside the container (`COPY … TO PROGRAM`).** Lost: the dump's one remaining value — a logical copy that survives corruption of the physical ones — did not weigh as much as a nightly job, a credential file, and a lifecycle rule of its own; pgBackRest keeps two full backup sets.
- **Rebuilding the archival image on every deploy.** Lost: every deploy pays the build, and postgres is recreated whenever the floating `postgres:17-alpine` base moves; the content-addressed tag rebuilds on input change only.
- **Reporting the jobs to kuma as before, or to kuma and Healthchecks both.** Lost: a kuma push monitor answers one question — did a beat arrive — and carries neither the job's output nor an explicit failure, while a Healthchecks check holds the job's period and grace, records `/start` and the job body, and turns up only on a success ping; two reporters would have meant two alert paths for one job.

## Acceptance criteria

- After a deploy, the host holds no backup or prune cron entry, no heartbeat supervisor conf, and none of the six scripts: the entries, the program, and the files the playbook had installed are removed by the deploy itself.
- The sweep runs at `[retention].schedule` inside `markpost serve`, deletes exactly what the two prune commands delete under per-user and global retention, and reports the outcome to Healthchecks when a ping URL is set.
- The heartbeat probes `/api/v1/ready` inside the container every `[heartbeat].interval` and pushes the verdict to kuma when a push URL is set.
- The archival image runs the backup at 04:45 and the check at 05:30 through its own crond as the postgres user, reports both to Healthchecks, and an unreachable Healthchecks leaves the job's result unchanged.
- No logical dump is taken and no drill runs inside the container; the drill's successor is recorded here as deferred.

## Risks

- **A dead container is silent from a new place.** With the heartbeat inside the server, a stopped container sends no `down` beat; kuma's own retry window on the missing beats is what catches it, and the edge monitors see the outage first either way.
- **Both schedulers run in UTC.** The host cron followed the host's zone; a host that did not run in UTC sees its jobs move by the offset.
- **Self-hosters get a sweep they did not opt into.** On the published image the sweep runs by default, so an operator who never pruned has expiry applied at the first 04:15 UTC unless they set `[retention].schedule = "off"`. The predicates are unchanged: nothing expires that the manual commands would not have deleted.
- **The sweep does not invalidate the origin render cache.** It deletes through the repository predicate, exactly as the on-demand prune commands do; the service-layer `PruneExpired`, which would also drop the cached renders, has no caller. That stays as it is by decision, so a pruned post's rendered page can be served from the origin cache until the entry is evicted or the process restarts — the behavior the host cron had too.
- **A second long-lived process in the postgres container.** crond runs as root beside postgres as PID 1, and the entrypoint wrapper has to keep postgres as PID 1 — the process `docker stop` signals — on every base-image bump.
- **A stale image reads as a late check.** crond is baked into the image, so a container still on an image older than this change has no crond, and its Healthchecks check simply goes late; the runbook names the two commands that tell a missing crond from a failing job.
- **Deferred, each a follow-up of its own:** the mechanism of the external restore drill; the B2 lifecycle rule for `dumps/*` and the dump objects it governed; cache invalidation on the sweep.
- **Operator steps the playbook cannot take.** In kuma, the two `db backup (push)` monitors are deleted; in Healthchecks, the checks `markpost-<env>-backup`, `markpost-<env>-backup-check`, and `markpost-<env>-retention` are created; `healthchecks_ping_key` goes into the vault and `healthchecks_ping_url` into `group_vars/<env>/vars.yml`; the vaulted `kuma_backup_url` is removed (`python3 scripts/vault.py remove <env> kuma_backup_url`); the retired `*.log` files stay under the app directory for the operator to delete.
