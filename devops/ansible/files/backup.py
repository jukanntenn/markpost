#!/usr/bin/env python3
"""Scheduled pgBackRest jobs for the markpost DR stack (MRFC
2026-07-09-wal-archival-disaster-recovery): a nightly backup and a nightly
health check, baked into the postgres-archival image and run by the
container's own crond (crontab /etc/markpost/crontabs/postgres).

crond runs both jobs as the postgres user — the user archive_command runs as —
so pgbackrest's lock dir (/tmp/pgbackrest) is never recreated root-owned: a
0700 root dir there denies postgres the stat on the stop file and stalls WAL
archiving (rehearsed on staging 2026-10-03).

Each job reports to its own Healthchecks check through a bare ping URL in
HEALTHCHECKS_<JOB>_URL: /start opens a run, a plain ping closes it as
successful, /fail closes it as failed. Pinging is fail-open — an unreachable
or unconfigured Healthchecks is logged and never changes the job's exit code,
which stays the tool's own. A missed ping is itself the signal: the check goes
late.

backup   a full base backup on the first of each month, an incremental page
         scan every other day — transfer scales with writes (~0.12/s here),
         not with stored data.
check    three probes, one verdict: pgbackrest check (the WAL archive
         round-trip), freshness (no backup newer than 26h means silent backup
         death), and pg_wal growth (un-archived segments piling up is the
         disk-full failure mode that kills the write path; more than 128
         segments / 2 GB is the tripwire).

Standard library only, per house rule for script-type programs.
"""

import argparse
import datetime
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.request

STANZA = "markpost"
POSTGRES_USER = "markpost"
POSTGRES_DB = "markpost"
FRESHNESS_SECONDS = 26 * 3600
WAL_TRIPWIRE_SEGMENTS = 128
PING_TIMEOUT_SECONDS = 10
PING_ATTEMPTS = 3
# Healthchecks keeps roughly this many bytes of a ping body (PING_BODY_LIMIT);
# the tail is what a failure's reason sits in.
PING_BODY_BYTES = 10_000


def pgbackrest(*args: str) -> subprocess.CompletedProcess:
    # Console log on stdout, errors on stderr: merged so the replay keeps both
    # in order.
    return subprocess.run(
        ["pgbackrest", f"--stanza={STANZA}", *args],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
    )


def run_backup() -> tuple[int, str]:
    # Day 1 takes the full; every other run is an incremental against the
    # latest full.
    backup_type = "full" if datetime.datetime.now(datetime.timezone.utc).day == 1 else "incr"
    proc = pgbackrest("backup", f"--type={backup_type}")
    print(proc.stdout, end="")
    return proc.returncode, f"{backup_type} backup exit {proc.returncode}\n{proc.stdout}"


def backup_age_seconds() -> float | None:
    repos = json.loads(pgbackrest("info", "--output=json").stdout)
    stops = []
    for repo in repos:
        for backup in repo.get("backup", []):
            # pgbackrest 2.5x nests epoch stamps under "timestamp"; accept a
            # flat ISO "stop" too so both schema generations work.
            ts = backup.get("timestamp")
            stop = ts.get("stop") if isinstance(ts, dict) else backup.get("stop")
            if stop is None:
                continue
            if isinstance(stop, str):
                parsed = datetime.datetime.fromisoformat(stop)
                if parsed.tzinfo is None:
                    parsed = parsed.replace(tzinfo=datetime.timezone.utc)
                stops.append(parsed.timestamp())
            else:
                stops.append(float(stop))
    if not stops:
        return None
    newest = datetime.datetime.fromtimestamp(max(stops), tz=datetime.timezone.utc)
    return (datetime.datetime.now(datetime.timezone.utc) - newest).total_seconds()


def wal_segment_count() -> int:
    proc = subprocess.run(
        ["psql", "-U", POSTGRES_USER, "-d", POSTGRES_DB, "-tAc",
         "SELECT count(*) FROM pg_ls_waldir()"],
        capture_output=True,
        text=True,
    )
    try:
        return int(proc.stdout.strip())
    except ValueError:
        return 0


def run_check() -> tuple[int, str]:
    failures: list[str] = []
    details: list[str] = []

    proc = pgbackrest("check")
    if proc.returncode != 0:
        failures.append("archive round-trip check failed")
        details.append(proc.stdout)

    age = backup_age_seconds()
    if age is None or age > FRESHNESS_SECONDS:
        failures.append(f"no backup newer than 26h (age={'none' if age is None else f'{age:.0f}s'})")

    segments = wal_segment_count()
    if segments > WAL_TRIPWIRE_SEGMENTS:
        failures.append(f"pg_wal holds {segments} segments — archive stall filling the disk")

    if failures:
        print(f"ERROR: {'; '.join(failures)}", file=sys.stderr)
        for detail in details:
            print(detail, end="", file=sys.stderr)
        return 1, "; ".join(failures) + "\n" + "".join(details)
    verdict = f"ok (age={age:.0f}s, pg_wal segments={segments})"
    print(f"check: {verdict}")
    return 0, verdict


JOBS = {"backup": run_backup, "check": run_check}


class Healthchecks:
    """Fail-open pings to one check. `url` is the bare ping endpoint."""

    def __init__(self, url: str) -> None:
        self.url = url.rstrip("/")

    def start(self) -> None:
        self._ping("/start")

    def success(self, body: str) -> None:
        self._ping("", body)

    def fail(self, body: str) -> None:
        self._ping("/fail", body)

    def _ping(self, suffix: str, body: str | None = None) -> None:
        if not self.url:
            return
        target = self.url + suffix
        data = body[-PING_BODY_BYTES:].encode() if body is not None else None
        for attempt in range(1, PING_ATTEMPTS + 1):
            reason = ""
            try:
                request = urllib.request.Request(
                    target, data=data, method="POST" if data is not None else "GET"
                )
                with urllib.request.urlopen(request, timeout=PING_TIMEOUT_SECONDS):
                    return
            except urllib.error.HTTPError as err:
                if err.code < 500:
                    # 4xx is a wrong URL, not an outage: retrying cannot fix it.
                    print(f"healthchecks rejected the ping: HTTP {err.code} {target}", file=sys.stderr)
                    return
                reason = f"HTTP {err.code}"
            except Exception as err:
                # Fail-open is the whole point: an unresolvable name, a
                # timeout, a malformed URL — none may change the job's result.
                reason = f"{type(err).__name__}: {err}"
            print(
                f"healthchecks ping {suffix or '/'} failed "
                f"(attempt {attempt}/{PING_ATTEMPTS}): {reason}",
                file=sys.stderr,
            )
            if attempt < PING_ATTEMPTS:
                time.sleep(attempt)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter
    )
    parser.add_argument("job", choices=sorted(JOBS))
    job = parser.parse_args(argv).job

    healthchecks = Healthchecks(os.environ.get(f"HEALTHCHECKS_{job.upper()}_URL", ""))
    if not healthchecks.url:
        print(f"HEALTHCHECKS_{job.upper()}_URL is not set; running without pings")
    healthchecks.start()
    try:
        code, output = JOBS[job]()
    except Exception as exc:
        healthchecks.fail(f"{type(exc).__name__}: {exc}")
        raise
    (healthchecks.fail if code else healthchecks.success)(output)
    return code


if __name__ == "__main__":
    sys.exit(main())
