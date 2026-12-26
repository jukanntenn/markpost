# Backup and restore

English | [中文](backup.zh.md)

Operating guide for markpost's disaster-recovery backups: pgBackRest WAL archival to Backblaze B2, with the nightly backup and health check running inside the postgres container (design and rationale: [the WAL-archival MRFC](../.agents/rfcs/implemented/architecture/2026-07-09-wal-archival-disaster-recovery.md); which component runs each scheduled job and reports it: [the scheduled-jobs RFC](../.agents/rfcs/implemented/architecture/2026-12-16-scheduled-jobs-ownership.md); current posture: [`specs/backend/disaster-recovery.md`](../specs/backend/disaster-recovery.md)). The tier covers **staging and production** — staging is the promotion gate and must rehearse the production shape — each against its own bucket, activated when that environment's vault defines `b2_repo_key_id`; until then the deploy stays byte-identical to the pre-backup pipeline. dev runs without backups.

<a id="b2-provisioning"></a>

## B2 provisioning (once per environment, before first activation)

1. Create the environment's bucket — `markpost-backups` (production) or `markpost-backups-staging` (staging) — with **versioning enabled** — a compromised host can then only add objects, never overwrite history.
2. Create a bucket-restricted application key with `writeFiles`, `readFiles`, `listFiles` capabilities and **no `deleteFiles`** — expiry is executed by B2's server-side lifecycle, which does not go through this key.
3. Add a lifecycle rule for the `markpost/` (pgBackRest repo) prefix: leave it to the repo's own `repo1-retention-full=2` management, with noncurrent expiry after 30 days as a backstop.
4. Vault the key pair (see the [vault section](#vault-variables)) and deploy.

<a id="vault-variables"></a>

## Vault variables

One pair per environment — production below, staging the same against `group_vars/staging/vault.yml` with that bucket's key:

```sh
python3 scripts/vault.py set production b2_repo_key_id b2_repo_app_key
```

The nightly jobs report to Healthchecks when two more variables exist: `healthchecks_ping_key` in the environment's vault — the ping key of the Healthchecks project that holds the checks — and `healthchecks_ping_url` in `group_vars/all.yml`, the ping endpoint every environment reaches by name, `https://hc.lan.bytehome.fun/ping/`. Without the key the jobs run unreported and only their output in `docker compose logs postgres` tells the outcome.

The `markpost` project holds these two checks for staging and production, by slug, created through the management API (`POST /api/v3/checks/` with the project's read-write key and `unique: ["slug"]`, so the same request updates in place); the retention sweep's check is the runbook's ([docs/monitoring.md](monitoring.md#scheduled-jobs)). Each run opens its check with `/start` and closes it with a success ping or with `/fail` carrying the job's output; a ping that cannot be delivered is logged and never fails the job, so the check going late is itself the alert. Check settings:

| Slug                          | Schedule (cron, UTC) | Grace |
| ----------------------------- | -------------------- | ----- |
| `markpost-<env>-backup`       | `45 4 * * *`         | 2 h   |
| `markpost-<env>-backup-check` | `30 5 * * *`         | 1 h   |

<a id="activation"></a>

## First activation (safe order)

The deploy applies the archival GUCs (`archive_mode=on` needs the postgres restart the recreate already is). After it, initialize the stanza and take the first full immediately — WAL accumulated without a base backup is unusable:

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

crond in the `postgres-archival` image runs both jobs as the postgres user, and their output lands in `docker compose logs postgres`. The image tag names the content of `postgres-archival.Dockerfile` and `backup.py`, so compose rebuilds the image exactly when either file changes.

pgBackRest's full and incremental backups are the only copies: there is no logical dump, and no restore drill is scheduled — both are decisions with open follow-ups in [the scheduled-jobs RFC](../.agents/rfcs/implemented/architecture/2026-12-16-scheduled-jobs-ownership.md).

RPO is bounded by the WAL tail (`archive_timeout=300` → ≤ 5 minutes of writes); RTO is ~30–45 minutes with the 3 Mbps restore download as the premise.

<a id="disaster-recovery"></a>

## Disaster recovery runbook

1. Provision a replacement VPS and run the usual deploy (the vault carries the B2 credentials; the archival tier comes up with it).
2. Stop the postgres service before touching the data dir: `docker compose stop postgres`.
3. Restore the latest backup set: `docker compose run --rm --entrypoint pgbackrest postgres --stanza=markpost restore` (empty `pgdata` volume; add `--type=time --target="…"` for PITR to an earlier moment — deleted-then-pruned rows come back for the next retention sweep to re-prune).
4. Start postgres: `docker compose up -d postgres` — WAL replays automatically to the archive end. The restored cluster fetches that WAL through `restore_command`, which pgBackRest writes into `postgresql.auto.conf`, so it needs the `pgbackrest.conf` mount and the B2 credentials the compose service already carries.
5. Verify (`/api/v1/ready`, spot-check row counts), repoint DNS/CDN if the IP changed.
6. Take a fresh full backup immediately — this resets the RPO clock for any follow-on incident.

<a id="failure-modes"></a>

## Failure modes

- **`backup.py check` reports a round-trip failure** — B2 unreachable or credentials broken; watch `pg_wal` growth (the check trips at 128 segments / 2 GB) and fix before the 40 GB disk fills: un-archived segments cannot be recycled and a full disk stops the write path.
- **Freshness probe fails (no backup in 26 h)** — the nightly backup died or never ran; read `docker compose logs postgres` for `backup.py`'s output and `docker compose exec --user postgres postgres pgbackrest --stanza=markpost info` for what the repo holds.
- **A Healthchecks check goes late with no `/fail`** — crond is not running in the container or the image is stale. `docker compose exec postgres ps -o pid,user,args` must list a `crond` process owned by root, and `docker compose images postgres` must show the tag the deploy rendered into `docker-compose.yml`.
