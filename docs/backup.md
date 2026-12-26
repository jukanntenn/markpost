# Backup and restore

English | [中文](backup.zh.md)

Operating guide for markpost's disaster-recovery backups: pgBackRest WAL archival to Backblaze B2, with nightly backup and check inside the postgres container. Design: [the WAL-archival RFC](../.agents/rfcs/implemented/architecture/2026-07-09-wal-archival-disaster-recovery.md); job ownership: [the scheduled-jobs RFC](../.agents/rfcs/implemented/architecture/2026-12-16-scheduled-jobs-ownership.md). Covers **staging and production** — staging rehearses the production shape — each its own bucket, activated when the environment's vault defines `b2_repo_key_id`. dev runs without backups.

## Resilience posture

- **Single instance.** One VPS runs the markpost container and a sibling Postgres — no replica, no shared cache. In-memory state (render cache, rate-limit buckets) is process-local and rebuilt on restart.
- **Archival tier provisioned by deploy, activated per environment.** Vaulting `b2_repo_key_id` swaps postgres to the archival image, applies the archival GUCs, and templates the B2 repo config; without it the tier is omitted.
- **Backups are immutable and observed.** The B2 bucket is versioned, the upload key holds no delete capability, and the nightly check verifies archive round-trip, freshness, and `pg_wal` growth, reporting to Healthchecks. No logical dump is a rejected decision; the restore drill mechanism is deferred.
- **Read path survives origin death.** Edge-cached posts stay readable to their one-hour TTL while the origin is down; only writes and uncached reads wait. Data is retention-managed ephemeral content (7-day default, per-user overrides; VIP retention is configurable).

## Recovery matrix

| Failure                        | Recovery                                                                                                     |
| ------------------------------ | ------------------------------------------------------------------------------------------------------------ |
| VPS crash (restartable)        | restart; RPO = 0                                                                                             |
| VPS destroyed / host data loss | new VPS, restore from object storage; RPO ≤ 5 min (`archive_timeout=300` WAL tail); RTO ~30–45 min at 3 Mbps |
| Postgres data-file corruption  | PITR to before corruption; `repo1-retention-full=2` keeps the predating full until two newer fulls exist     |
| Accidental `DELETE`            | PITR to before deletion; pruned rows return, then the sweep re-prunes them                                   |
| Cloudflare outage              | existing posts readable from the edge; writes return when Cloudflare recovers                                |
| Object-store outage (rare)     | new backups stall; existing intact; B2 is multi-replica; the `pg_wal` growth tripwire alerts                 |

<a id="b2-provisioning"></a>

## B2 provisioning (once per environment, before first activation)

1. Create the bucket — `markpost-backups` (production) or `markpost-backups-staging` (staging) — with **versioning enabled**.
2. Create a bucket-restricted application key with `writeFiles`, `readFiles`, `listFiles` and **no `deleteFiles`**.
3. Add a lifecycle rule for the `markpost/` (pgBackRest repo) prefix: `repo1-retention-full=2` manages retention; noncurrent expiry after 30 days is the backstop.
4. Vault the key pair (see [the vault section](#vault-variables)) and deploy.

<a id="vault-variables"></a>

## Vault variables

One pair per environment — production below; staging writes `group_vars/staging/vault.yml` with that bucket's key:

```sh
python3 scripts/vault.py set production b2_repo_key_id b2_repo_app_key
```

The nightly jobs report to Healthchecks when `healthchecks_ping_key` is vaulted and `healthchecks_ping_url` is set in `group_vars/all.yml` — the ping endpoint every environment reaches by name, `https://hc.lan.bytehome.fun/ping/`. Without the key, jobs run unreported and only `docker compose logs postgres` shows results. Both checks live in the Healthchecks project `markpost` for staging and production, by slug, created through the management API (`POST /api/v3/checks/` with the project's read-write key and `unique: ["slug"]`, so the same request updates in place); the retention sweep's check is in [monitoring.md](monitoring.md#scheduled-jobs). Each run opens its check with `/start` and closes it with a success ping or `/fail` carrying the job's output; a ping that cannot be delivered is logged and never fails the job, so a late check is itself the alert. Settings:

| Slug                          | Schedule (cron, UTC) | Grace |
| ----------------------------- | -------------------- | ----- |
| `markpost-<env>-backup`       | `45 4 * * *`         | 2 h   |
| `markpost-<env>-backup-check` | `30 5 * * *`         | 1 h   |

<a id="activation"></a>

## First activation (safe order)

The deploy applies the archival GUCs (`archive_mode=on` needs the postgres restart the recreate already is). Then initialize the stanza and take the first full — WAL without a base backup is unusable:

```sh
docker compose exec --user postgres postgres pgbackrest --stanza=markpost stanza-create
docker compose exec --user postgres postgres pgbackrest --stanza=markpost backup --type=full
docker compose exec --user postgres postgres pgbackrest --stanza=markpost check
```

<a id="schedule"></a>

## Standing schedule (inside the postgres container, off-peak)

| Time (UTC)  | Job                | What                                                               |
| ----------- | ------------------ | ------------------------------------------------------------------ |
| daily 04:45 | `backup.py backup` | incremental; full on the 1st of the month                          |
| daily 05:30 | `backup.py check`  | archive round-trip check + 26 h freshness + pg_wal growth tripwire |

<a id="disaster-recovery"></a>

## Disaster recovery runbook

1. Provision a replacement VPS and deploy (the vault carries the B2 credentials; the archival tier comes up with it).
2. Stop postgres before touching the data dir: `docker compose stop postgres`.
3. Restore the latest backup set: `docker compose run --rm --entrypoint pgbackrest postgres --stanza=markpost restore` (empty `pgdata`; add `--type=time --target="…"` for PITR).
4. Start postgres: `docker compose up -d postgres`; WAL replays to the archive end via `restore_command` (pgBackRest writes it into `postgresql.auto.conf`), needing the `pgbackrest.conf` mount and the service's B2 credentials.
5. Verify (`/api/v1/ready`, spot-check row counts); repoint DNS/CDN if the IP changed.
6. Take a fresh full backup immediately — this resets the RPO clock.

<a id="failure-modes"></a>

## Failure modes

- **Round-trip failure (`backup.py check`)** — B2 unreachable or credentials broken; watch `pg_wal` growth (trips at 128 segments / 2 GB) and fix before the 40 GB disk fills: un-archived segments cannot be recycled and a full disk stops writes.
- **Freshness probe fails (no backup in 26 h)** — nightly backup died or never ran; check `docker compose logs postgres` for `backup.py` output and `docker compose exec --user postgres postgres pgbackrest --stanza=markpost info` for the repo.
- **Healthchecks check goes late, no `/fail`** — crond is down or the image is stale. `docker compose exec postgres ps -o pid,user,args` must list a root-owned `crond`; `docker compose images postgres` must show the deploy-rendered tag.
