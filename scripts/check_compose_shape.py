#!/usr/bin/env python3
"""Compose shape gate (prek hook compose-shape): the compose family keeps one
production shape.

The compose files fork by audience on purpose — a self-contained quick start,
an ephemeral acceptance stack, a rate-limit-relaxed e2e stack, a
resource-capped load test — so their shared parts are asserted rather than
factored out. The standard is read from its owner, the production render of
the deploy compose template: the Postgres GUC set and values, the postgres
image pin, the log-rotation cap, and, wherever the shared socket volume is
mounted, a pg_isready healthcheck through that socket. A retune edits the
template and the gate follows it without edits; the unit suite pins what the
gate looks at, so a template edit cannot silently shrink that.

EXEMPT is the record of intended divergence, per file and per check.
"""

from __future__ import annotations

import os
import subprocess
import sys
from pathlib import Path

import ansible_fixtures

ROOT = Path(__file__).resolve().parent.parent
TEMPLATE = "devops/ansible/templates/docker-compose.yml.j2"
STANDARD_SCENARIO = "production (oauth + cloudflare + certs)"
SOCKET_DIR = "/var/run/postgresql"
SOCKET_PROBE = f"pg_isready -h {SOCKET_DIR}"

EXEMPT = {
    "docker/docker-compose.yml": {
        "gucs": "the quick start runs the image-default Postgres tuning",
    },
    "e2e/docker-compose.yml": {
        "gucs": "the e2e stack runs the image-default Postgres tuning",
        "log_cap": "the e2e stack is torn down after every run, so its logs need no cap",
    },
}

try:
    import yaml
except ImportError:  # main reports the missing tool instead of the module failing to import
    yaml = None


class Unavailable(Exception):
    """A tool the gate needs is missing; the caller decides whether that skips or fails."""


def command_settings(command: list | None) -> dict[str, str]:
    """The `-c name=value` pairs of a postgres command, in its list or string form."""
    tokens = [token for item in command or [] for token in str(item).split()]
    settings = {}
    for index, token in enumerate(tokens[:-1]):
        if token == "-c" and "=" in tokens[index + 1]:
            name, value = tokens[index + 1].split("=", 1)
            settings[name] = value
    return settings


def healthcheck_text(service: dict) -> str:
    test = service.get("healthcheck", {}).get("test", [])
    return " ".join(str(part) for part in test) if isinstance(test, list) else str(test)


def uses_shared_socket(doc: dict) -> bool:
    """Whether any service mounts a volume on the Postgres socket directory."""
    return any(
        str(mount).rstrip("/").endswith(":" + SOCKET_DIR)
        for service in doc.get("services", {}).values()
        for mount in service.get("volumes", [])
    )


def standard() -> dict:
    """The production shape, read from the production render of the deploy compose template."""
    fixtures = ansible_fixtures.load()
    if yaml is None or fixtures is None:
        raise Unavailable("jinja2 or PyYAML is missing, so the deploy compose template cannot be rendered")
    rendered = ansible_fixtures.render(fixtures, TEMPLATE.rsplit("/", 1)[-1], fixtures.SCENARIOS[STANDARD_SCENARIO])
    return shape(yaml.safe_load(rendered)["services"]["postgres"])


def shape(postgres: dict) -> dict:
    """What the gate compares of one compose document, taken from its postgres service."""
    return {
        "gucs": command_settings(postgres.get("command")),
        "image": postgres.get("image"),
        "log_cap": postgres.get("logging"),
        "healthcheck": healthcheck_text(postgres),
    }


def disagreements(path: str, doc: dict, standard_shape: dict) -> list[str]:
    """Ways the compose document at `path` departs from `standard_shape`, beyond its recorded exemptions."""
    services = doc.get("services", {})
    postgres = services.get("postgres")
    if postgres is None:
        return ["no postgres service"]

    exempt = EXEMPT.get(path, {})
    problems = []
    gucs = command_settings(postgres.get("command"))
    if "gucs" not in exempt and gucs != standard_shape["gucs"]:
        problems.append(f"Postgres GUCs {gucs} differ from the production render {standard_shape['gucs']}")

    if postgres.get("image") != standard_shape["image"]:
        problems.append(f"postgres image {postgres.get('image')!r} is not the production pin {standard_shape['image']!r}")

    # One-shots (`restart: "no"`) exit on their own and leave no log to rotate.
    if "log_cap" not in exempt:
        for name, service in services.items():
            if service.get("restart") != "no" and service.get("logging") != standard_shape["log_cap"]:
                problems.append(
                    f"service {name} logs with {service.get('logging')}, production caps at {standard_shape['log_cap']}"
                )

    if uses_shared_socket(doc) and SOCKET_PROBE not in healthcheck_text(postgres):
        problems.append(f"postgres healthcheck {healthcheck_text(postgres)!r} does not probe the shared socket")
    return problems


def stale_exemptions(files: list[str]) -> list[str]:
    """Recorded divergences whose file is gone; the record must not outlive what it explains."""
    return [f"EXEMPT names {path}, which is not a compose file in the tree" for path in sorted(EXEMPT) if path not in files]


def compose_files() -> list[str]:
    """Every compose file in the tree but the deploy template, which owns the standard."""
    out = subprocess.run(
        ["git", "ls-files", "--cached", "--others", "--exclude-standard"],
        cwd=ROOT, capture_output=True, text=True, check=True,
    )
    names = {p for p in out.stdout.splitlines() if "docker-compose" in p.rsplit("/", 1)[-1]}
    return sorted(p for p in names if not p.endswith(".j2") and (ROOT / p).is_file())


def main() -> int:
    try:
        standard_shape = standard()
    except Unavailable as exc:
        print(f"[compose-shape] skipped: {exc}", file=sys.stderr)
        # A local run without the tool skips; CI must not pass on a skipped gate.
        return 1 if os.environ.get("CI") else 0

    files = compose_files()
    failures = stale_exemptions(files)
    for path in files:
        doc = yaml.safe_load((ROOT / path).read_text()) or {}
        failures += [f"{path}: {problem}" for problem in disagreements(path, doc, standard_shape)]
    for failure in failures:
        print(f"[compose-shape] {failure}", file=sys.stderr)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
