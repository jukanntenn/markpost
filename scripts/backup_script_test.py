#!/usr/bin/env python3
"""Unit tests for devops/ansible/files/backup.py (stdlib unittest).

Hermetic: the script is imported by path, pgbackrest and psql are replaced by
recorded answers, and Healthchecks is a local HTTP server that records every
ping. What the tests pin is the verdict logic, the exit codes crond sees, and
that a ping can never fail the job it reports on.

The image-level behaviour — the crontab, the postgres-user switch, job output
on the container's stdio — is verified against the built image, not here.
"""

from __future__ import annotations

import contextlib
import datetime
import importlib.util
import io
import json
import os
import socket
import subprocess
import sys
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from unittest import mock

SCRIPT = Path(__file__).resolve().parent.parent / "devops" / "ansible" / "files" / "backup.py"


def load_backup():
    spec = importlib.util.spec_from_file_location("backup", SCRIPT)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


backup = load_backup()


class Clock(datetime.datetime):
    """A datetime whose now() stands still where a test puts it."""

    current = datetime.datetime(2026, 12, 16, 6, 0, tzinfo=datetime.timezone.utc)

    @classmethod
    def now(cls, tz=None):
        return cls.current if tz else cls.current.replace(tzinfo=None)


class Tools:
    """Stands in for pgbackrest and psql: records every argv and plays back
    the answers a test queued, by subcommand."""

    def __init__(self, **answers: subprocess.CompletedProcess | str):
        self.answers = answers
        self.argvs: list[list[str]] = []

    def __call__(self, argv, **_kwargs):
        self.argvs.append(list(argv))
        if argv[0] == "psql":
            return subprocess.CompletedProcess(argv, 0, stdout=str(self.answers.get("psql", "12")))
        answer = self.answers[argv[2]]
        if isinstance(answer, str):
            return subprocess.CompletedProcess(argv, 0, stdout=answer)
        return answer


def pgbackrest_ok(log="INFO: command end: completed successfully") -> subprocess.CompletedProcess:
    return subprocess.CompletedProcess(["pgbackrest"], 0, stdout=log)


def info_with_backup_stopped(hours_ago: float | None) -> str:
    """pgbackrest info --output=json with one backup stopped hours_ago ago,
    or with no backup at all."""
    if hours_ago is None:
        return json.dumps([{"backup": []}])
    stopped = (Clock.current - datetime.timedelta(hours=hours_ago)).timestamp()
    return json.dumps([{"backup": [{"type": "full", "timestamp": {"stop": stopped}}]}])


class Pings:
    """A local Healthchecks stand-in that records every ping it receives."""

    def __init__(self, status: int = 200):
        self.requests: list[tuple[str, str, str]] = []
        pings = self

        class Handler(BaseHTTPRequestHandler):
            def _handle(self):
                length = int(self.headers.get("Content-Length") or 0)
                body = self.rfile.read(length).decode() if length else ""
                pings.requests.append((self.command, self.path, body))
                self.send_response(status)
                self.end_headers()

            do_GET = do_POST = _handle

            def log_message(self, *args):
                pass

        self.server = HTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.url = f"http://127.0.0.1:{self.server.server_port}/ping/key/backup"

    def paths(self) -> list[str]:
        return [f"{method} {path}" for method, path, _ in self.requests]

    def close(self):
        self.server.shutdown()
        self.server.server_close()


def closed_port_url() -> str:
    """A URL nothing listens on: the port was bound a moment ago and released."""
    with socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        return f"http://127.0.0.1:{probe.getsockname()[1]}/ping/key/backup"


def run_job(job: str, tools: Tools, env: dict[str, str], clock: type[datetime.datetime] | None = None):
    """Run one job the way crond does, with the tools and the clock replaced.
    Returns (exit code, what the job printed)."""
    out, err = io.StringIO(), io.StringIO()
    patches = [
        mock.patch.object(backup.subprocess, "run", tools),
        mock.patch.object(backup.time, "sleep"),
        mock.patch.dict(os.environ, env, clear=False),
    ]
    if clock is not None:
        patches.append(mock.patch.object(backup.datetime, "datetime", clock))
    with contextlib.ExitStack() as stack:
        for patch in patches:
            stack.enter_context(patch)
        stack.enter_context(contextlib.redirect_stdout(out))
        stack.enter_context(contextlib.redirect_stderr(err))
        try:
            code = backup.main([job])
        finally:
            os.environ.pop("HEALTHCHECKS_BACKUP_URL", None)
            os.environ.pop("HEALTHCHECKS_CHECK_URL", None)
    return code, out.getvalue() + err.getvalue()


class BackupJob(unittest.TestCase):
    def setUp(self):
        self.pings = Pings()
        self.addCleanup(self.pings.close)
        self.env = {"HEALTHCHECKS_BACKUP_URL": self.pings.url}

    def test_success_opens_and_closes_the_run_and_exits_zero(self):
        tools = Tools(backup=pgbackrest_ok("INFO: new backup label = 20261216-044500F"))

        code, output = run_job("backup", tools, self.env)

        self.assertEqual(code, 0)
        self.assertEqual(self.pings.paths(), ["GET /ping/key/backup/start", "POST /ping/key/backup"])
        self.assertIn("incr backup exit 0", self.pings.requests[1][2])
        # pgbackrest's own log is replayed, so docker logs keep it.
        self.assertIn("new backup label", output)

    def test_failure_reports_fail_with_the_output_and_keeps_the_exit_code(self):
        tools = Tools(backup=subprocess.CompletedProcess(["pgbackrest"], 32, stdout="ERROR: [032]: no prior backup exists"))

        code, _ = run_job("backup", tools, self.env)

        self.assertEqual(code, 32)
        self.assertEqual(self.pings.paths(), ["GET /ping/key/backup/start", "POST /ping/key/backup/fail"])
        self.assertIn("ERROR: [032]: no prior backup exists", self.pings.requests[1][2])

    def test_the_first_of_the_month_takes_a_full_backup(self):
        tools = Tools(backup=pgbackrest_ok())
        first = type("First", (Clock,), {"current": Clock.current.replace(day=1)})

        run_job("backup", tools, self.env, clock=first)

        self.assertIn("--type=full", tools.argvs[0])

    def test_every_other_day_takes_an_incremental(self):
        tools = Tools(backup=pgbackrest_ok())

        run_job("backup", tools, self.env, clock=Clock)

        self.assertEqual(tools.argvs[0], ["pgbackrest", "--stanza=markpost", "backup", "--type=incr"])


class CheckJob(unittest.TestCase):
    def setUp(self):
        self.pings = Pings()
        self.addCleanup(self.pings.close)
        self.env = {"HEALTHCHECKS_CHECK_URL": self.pings.url}

    def run_check(self, *, hours_ago: float = 1.0, check=None, segments="12"):
        tools = Tools(check=check or pgbackrest_ok(), info=info_with_backup_stopped(hours_ago), psql=segments)
        return run_job("check", tools, self.env, clock=Clock), tools

    def test_healthy_backups_pass_with_the_measurements_in_the_ping(self):
        (code, _), tools = self.run_check(hours_ago=2.5, segments="7")

        self.assertEqual(code, 0)
        self.assertEqual(self.pings.paths(), ["GET /ping/key/backup/start", "POST /ping/key/backup"])
        self.assertEqual(self.pings.requests[1][2], "ok (age=9000s, pg_wal segments=7)")
        self.assertEqual([argv[0] for argv in tools.argvs], ["pgbackrest", "pgbackrest", "psql"])

    def test_every_probe_names_its_own_failure(self):
        (code, output), _ = self.run_check(
            check=subprocess.CompletedProcess(["pgbackrest"], 1, stdout="ERROR: [037]: unable to push"),
            hours_ago=27,
            segments="129",
        )
        self.assertEqual(code, 1)
        self.assertEqual(self.pings.paths(), ["GET /ping/key/backup/start", "POST /ping/key/backup/fail"])
        for failure in (
            "archive round-trip check failed",
            "no backup newer than 26h",
            "pg_wal holds 129 segments",
        ):
            self.assertIn(failure, self.pings.requests[1][2])
            self.assertIn(failure, output)
        # The tool's own reason travels with the verdict.
        self.assertIn("ERROR: [037]: unable to push", self.pings.requests[1][2])

    def test_an_empty_repository_reads_as_no_backup_at_all(self):
        (code, _), _ = self.run_check(hours_ago=None)

        self.assertEqual(code, 1)
        self.assertEqual(self.pings.requests[1][2], "no backup newer than 26h (age=none)\n")

    def test_a_crashing_probe_is_reported_before_it_reraises(self):
        tools = Tools(check=pgbackrest_ok(), info="not json")

        with self.assertRaises(json.JSONDecodeError):
            run_job("check", tools, self.env, clock=Clock)

        self.assertEqual(self.pings.paths()[-1], "POST /ping/key/backup/fail")
        self.assertIn("JSONDecodeError", self.pings.requests[-1][2])


class FailOpen(unittest.TestCase):
    """A ping that cannot be delivered must never change the job's outcome."""

    def test_an_unreachable_healthchecks_leaves_the_job_successful(self):
        code, output = run_job("backup", Tools(backup=pgbackrest_ok()), {"HEALTHCHECKS_BACKUP_URL": closed_port_url()})

        self.assertEqual(code, 0)
        self.assertIn("attempt 3/3", output)

    def test_a_server_error_is_retried_then_abandoned(self):
        pings = Pings(status=503)
        self.addCleanup(pings.close)

        code, output = run_job("backup", Tools(backup=pgbackrest_ok()), {"HEALTHCHECKS_BACKUP_URL": pings.url})

        self.assertEqual(code, 0)
        self.assertEqual(pings.paths(), ["GET /ping/key/backup/start"] * 3 + ["POST /ping/key/backup"] * 3)
        self.assertIn("HTTP 503", output)

    def test_a_rejection_is_not_retried(self):
        pings = Pings(status=404)
        self.addCleanup(pings.close)

        code, _ = run_job("backup", Tools(backup=pgbackrest_ok()), {"HEALTHCHECKS_BACKUP_URL": pings.url})

        self.assertEqual(code, 0)
        self.assertEqual(pings.paths(), ["GET /ping/key/backup/start", "POST /ping/key/backup"])

    def test_an_unconfigured_healthchecks_runs_the_job_without_pings(self):
        code, output = run_job("backup", Tools(backup=pgbackrest_ok()), {"HEALTHCHECKS_BACKUP_URL": ""})

        self.assertEqual(code, 0)
        self.assertIn("HEALTHCHECKS_BACKUP_URL is not set; running without pings", output)

    def test_a_malformed_url_is_logged_and_the_job_still_runs(self):
        # A vaulted key without its ping base URL renders a relative target;
        # urlopen answers that with a ValueError, which is no OSError.
        tools = Tools(backup=pgbackrest_ok())

        code, output = run_job("backup", tools, {"HEALTHCHECKS_BACKUP_URL": "/ping/key/backup"})

        self.assertEqual(code, 0)
        self.assertEqual(tools.argvs, [["pgbackrest", "--stanza=markpost", "backup", "--type=incr"]])
        self.assertIn("ValueError: unknown url type", output)


if __name__ == "__main__":
    sys.exit(unittest.main())
