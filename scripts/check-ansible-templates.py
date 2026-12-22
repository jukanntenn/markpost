#!/usr/bin/env python3
"""Render devops/ansible/templates/*.j2 and verify the output still parses.

prek hook `ansible-templates`, in the lint group.

Why this exists: a formatter (djlint) used to rewrite these templates and
collapsed line-leading `{% if %}` / `{% endif %}` into the neighbouring line.
Ansible's template module renders with trim_blocks=True, which only strips the
newline after a block tag when that tag ends the line — so a collapsed tag
renders as `{% if x %}key = "v"` on one line and silently produces invalid
TOML/YAML. Nothing caught it until a deploy failed.

Every conditional branch is rendered, because the damage only shows up on one
side of an `{% if %}`. Every source in the directory is rendered too: one that
no parser here reads must name, in EXEMPT, the gate that judges its output.

The rendered compose additionally goes through `docker compose config -q`: the
engine's schema and interpolation checks are the part parsing cannot make.
"""

from __future__ import annotations

import os
from pathlib import Path
import shutil
import subprocess
import sys

try:
    import jinja2
    import yaml
except ImportError as exc:  # pragma: no cover - environment-dependent
    print(f"[ansible-templates] {exc.name} not installed, skipping")
    sys.exit(0)

import tomllib

# Mirrors ansible.builtin.template defaults.
JINJA_KWARGS = {
    "trim_blocks": True,
    "lstrip_blocks": False,
    "keep_trailing_newline": True,
    "undefined": jinja2.StrictUndefined,
}

BASE_VARS = {
    "ansible_managed": "Ansible managed",
    "app_name": "markpost",
    "app_path": "/home/deploy/docker/markpost",
    "caddy_port": 2053,
    "caddyfile": "/home/deploy/docker/markpost/Caddyfile",
    "cloudflare_cidrs": "173.245.48.0/20 2400:cb00::/32",
    "config_file": "/home/deploy/docker/markpost/config.toml",
    "db_password": "pw",
    "db_timezone": "UTC",
    "debug": False,
    "go_port": 7330,
    "host_port": 8089,
    "tls_profile": "http",
    "gateway_host": "markpost.example.com",
    "gateway_certs_dir": "/etc/caddy/certs/markpost",
    "image": "jukanntenn/markpost:v0.0.0",
    "jwt_access_signing_key": "a",
    "jwt_refresh_signing_key": "r",
    "admin_password": "p",
    "postgres_db": "markpost",
    "postgres_user": "markpost",
    # host_vars fact every inventory host defines (app_path above already
    # assumes it); config.toml interpolates the vaulted heartbeat push URL
    # into [heartbeat].kuma_url — the template guards on the variable.
    "user": "deploy",
    "kuma_heartbeat_url": "https://kuma.example.com/api/push/token",
    # set_fact the playbook derives from the archival Dockerfile and backup.py
    # before templating compose: the derived image's tag carries it.
    "archival_image_id": "0123456789ab",
    # group_vars/all.yml's one switch for the archival tier, as a plain value:
    # scripts/check_ansible.py evaluates the real derivation on the inventory,
    # so this copy only has to agree with the archival scenarios below. The
    # vaulted key pair itself stays OUT of BASE_VARS — only the dedicated
    # archival scenarios carry it, so renders stay non-archival by default
    # (check_compose asserts the branch shape from the scenario dict).
    "archival_enabled": False,
    # Same contract for the pgBackRest archival config: the templates assume
    # the non-secret repo knobs exist (group_vars/production).
    "b2_s3_endpoint": "s3.us-west-004.backblazeb2.com",
    "b2_s3_region": "us-west-004",
    "b2_bucket": "markpost-backups",
}

SCENARIOS = {
    "dev (no public_url, no oauth, no cloudflare)": {
        "env": "dev",
    },
    "staging (public_url, no oauth)": {
        "env": "staging",
        "public_url": "https://markpost.example.com",
        "trusted_proxies": '["127.0.0.1", "::1"]',
    },
    "staging (public_url + oauth)": {
        "env": "staging",
        "public_url": "https://markpost.example.com",
        "github_client_id": "cid",
        "github_client_secret": "secret",
    },
    "production (oauth + cloudflare + certs)": {
        "env": "production",
        "public_url": "https://markpost.example.com",
        "github_client_id": "cid",
        "github_client_secret": "secret",
        "cloudflare_api_token": "token",
        "cloudflare_zone_id": "zone",
        "retention_days": 30,
        "delivery_history_retention": "720h",
    },
    # An oauth id without a public_url must not emit a half-configured
    # redirect_url — the guard is `and public_url is defined`.
    "oauth id but no public_url": {
        "env": "staging",
        "github_client_id": "cid",
        "github_client_secret": "secret",
    },
    # The archival tier active: exercises the compose branch that swaps in the
    # derived postgres image, the archival GUCs, and the spool volume (the
    # tier's switch, `archival_enabled`). Staging rehearses the same shape as
    # the promotion gate, so it renders the archival branch too.
    "production (archival vault active)": {
        "env": "production",
        "public_url": "https://markpost.example.com",
        "pgbackrest_conf": "/home/deploy/docker/markpost/pgbackrest.conf",
        "archival_enabled": True,
        "b2_repo_key_id": "keyid",
        "b2_repo_app_key": "appkey",
    },
    "staging (archival vault active)": {
        "env": "staging",
        "public_url": "https://markpost.example.com",
        "pgbackrest_conf": "/home/deploy/docker/markpost/pgbackrest.conf",
        "archival_enabled": True,
        "b2_repo_key_id": "keyid",
        "b2_repo_app_key": "appkey",
    },
    # The image's backup jobs report to Healthchecks once the project ping
    # key is vaulted; without it they run unreported. Exercises both compose
    # env lines and the config's retention ping URL.
    "production (archival + healthchecks vault active)": {
        "env": "production",
        "public_url": "https://markpost.example.com",
        "pgbackrest_conf": "/home/deploy/docker/markpost/pgbackrest.conf",
        "archival_enabled": True,
        "b2_repo_key_id": "keyid",
        "b2_repo_app_key": "appkey",
        "healthchecks_ping_url": "https://hc.example.com/ping/",
        "healthchecks_ping_key": "pingkey",
    },
    # Healthchecks without the archival tier: the server's retention sweep
    # reports, while the stock postgres service carries no job env.
    "staging (healthchecks only)": {
        "env": "staging",
        "public_url": "https://markpost.example.com",
        "healthchecks_ping_url": "https://hc.example.com/ping/",
        "healthchecks_ping_key": "pingkey",
    },
}


def check_config(doc: dict, scenario: dict, fail) -> None:
    want_public_url = "public_url" in scenario
    has_public_url = "public_url" in doc["server"]
    if has_public_url is not want_public_url:
        fail(f"[server].public_url present={has_public_url}, want={want_public_url}")

    want_oauth = want_public_url and bool(scenario.get("github_client_id"))
    has_oauth = bool(doc["oauth"]["github"]["client_id"])
    if has_oauth is not want_oauth:
        fail(f"[oauth.github].client_id set={has_oauth}, want={want_oauth}")
    if want_oauth and not doc["oauth"]["github"].get("redirect_url"):
        fail("[oauth.github].redirect_url missing while oauth is configured")

    want_cf = bool(scenario.get("cloudflare_api_token"))
    if ("cloudflare" in doc) is not want_cf:
        fail(f"[cloudflare] present={'cloudflare' in doc}, want={want_cf}")

    if doc["db"]["driver"] != "postgresql":
        fail("[db].driver must be postgresql")
    # Both DSN forms work at runtime (MigrateUp opens the pool with lib/pq, which
    # takes either), so this guards escaping rather than parseability: the
    # password comes from the vault and is unconstrained, and the key-value form
    # would need it single-quoted and backslash-escaped, whereas the URL form
    # only needs the percent-encoding `| urlencode` already applies.
    dsn = doc["db"]["dsn"]
    if not dsn.startswith(("postgres://", "postgresql://")):
        fail(
            f"[db].dsn must be URL form so the password is percent-encoded, got {dsn[:24]!r}..."
        )
    if "password=" in dsn and " " in dsn:
        fail("[db].dsn looks like the libpq key-value form")
    if not doc["observability"]["log_dir"].startswith("/app/data"):
        fail("[observability].log_dir must live under the /app/data bind-mount")

    # The server owns its recurring jobs: the host cron and the supervisor
    # program that ran them are gone, so a render that lost either section
    # would leave a deployment with no heartbeat and no retention sweep.
    heartbeat = doc.get("heartbeat", {})
    caddy_ready = f"http://127.0.0.1:{scenario['caddy_port']}/api/v1/ready"
    if heartbeat.get("url") != caddy_ready:
        fail(f"[heartbeat].url must be the container's own Caddy ({caddy_ready}), got {heartbeat.get('url')!r}")
    if ("kuma_url" in heartbeat) is not ("kuma_heartbeat_url" in scenario):
        fail("[heartbeat].kuma_url present only when the vault defines kuma_heartbeat_url")
    retention = doc.get("retention", {})
    if not retention.get("schedule") or not retention.get("batch_size"):
        fail("[retention] must carry a schedule and a batch size")
    want_hc = "healthchecks_ping_key" in scenario
    if ("healthchecks_url" in retention) is not want_hc:
        fail(f"[retention].healthchecks_url present={'healthchecks_url' in retention}, want={want_hc}")
    if want_hc and retention["healthchecks_url"] != (
        f"{scenario['healthchecks_ping_url']}{scenario['healthchecks_ping_key']}/markpost-{scenario['env']}-retention"
    ):
        fail(f"[retention].healthchecks_url = {retention['healthchecks_url']!r}, want the retention check's bare ping URL")


def check_compose(doc: dict, scenario: dict, fail) -> None:
    mounts = doc["services"]["markpost"]["volumes"]
    # No environment mounts certs into the container any more — TLS moved to
    # the host Caddy gateway (the playbook copies the cert to /etc/caddy).
    if any("/app/certs" in m for m in mounts):
        fail("certs mount present; TLS terminates on the host gateway now")
    if not any(m.endswith("/app/data") for m in mounts):
        fail("/app/data bind-mount missing")
    for name in ("markpost", "postgres"):
        if "logging" not in doc["services"][name]:
            fail(f"service {name} has no logging cap")
    if scenario.get("b2_repo_key_id"):
        # Archival branch (MRFC 2026-07-09-wal-archival-disaster-recovery): the
        # postgres service must swap to the locally-built derived image, gain
        # the archival GUCs, and declare the spool volume.
        pg = doc["services"]["postgres"]
        if "build" not in pg:
            fail("archival branch must build the derived postgres image")
        cmd = pg["command"]
        if not any("archive_mode=on" in c for c in cmd):
            fail("archive_mode=on missing from postgres command")
        if not any("archive_timeout=300" in c for c in cmd):
            fail("archive_timeout=300 missing from postgres command")
        if not any("archive_command=pgbackrest" in c for c in cmd):
            fail("archive_command missing from postgres command")
        if "pgbackrest-spool" not in doc.get("volumes", {}):
            fail("pgbackrest-spool volume missing")
        # The tag names the build inputs so a rebuild follows a change to
        # the Dockerfile or backup.py and nothing else.
        if not pg["image"].endswith(f":17-{scenario['archival_image_id']}"):
            fail(f"archival image tag must carry the build-input id {scenario['archival_image_id']}")
        check_job_env(pg, scenario, fail)
    else:
        pg = doc["services"]["postgres"]
        if "build" in pg:
            fail("archival build leaked into a non-archival render")
        if any(str(c).startswith("archive_") for c in pg["command"]):
            fail("archival GUCs leaked into a non-archival render")
        if any(str(e).startswith("HEALTHCHECKS_") for e in pg.get("environment", [])):
            fail("backup job env leaked into a non-archival render")


def check_job_env(pg: dict, scenario: dict, fail) -> None:
    """The image's two jobs report to Healthchecks exactly when the project
    ping key is vaulted, each to its own check's bare ping URL."""
    want_hc = "healthchecks_ping_key" in scenario
    for var, slug in (("HEALTHCHECKS_BACKUP_URL", "backup"), ("HEALTHCHECKS_CHECK_URL", "backup-check")):
        lines = [str(line) for line in pg.get("environment", []) if str(line).startswith(var + "=")]
        if not want_hc:
            if lines:
                fail(f"{var} present without a vaulted healthchecks ping key")
            continue
        want = (
            f"{var}={scenario['healthchecks_ping_url']}{scenario['healthchecks_ping_key']}"
            f"/markpost-{scenario['env']}-{slug}"
        )
        if lines != [want]:
            fail(f"{var} = {lines}, want the bare ping URL of the {slug} check")


def parse_ini(text: str) -> dict:
    import configparser
    import io

    parser = configparser.ConfigParser()
    parser.read_string(text)
    return {s: dict(parser[s]) for s in parser.sections()}


def check_pgbackrest_conf(doc: dict, scenario: dict, fail) -> None:
    if "markpost" not in doc:
        fail("stanza section [markpost] missing")
        return
    if doc["markpost"].get("pg1-path") != "/var/lib/postgresql/data":
        fail("[markpost] pg1-path must match the compose pgdata volume mount")
    if doc["markpost"].get("pg1-socket-path") != "/var/run/postgresql":
        fail("[markpost] pg1-socket-path must match the shared socket volume")
    if "archive-push-queue-max" not in doc["global"]:
        # Backpressure is the mitigation for the archive-stall disk-full failure
        # mode (MRFC 2026-07-09-wal-archival-disaster-recovery Risks); a conf
        # that lost it would look fine until pg_wal filled the disk.
        fail("[global] archive-push-queue-max missing")


CHECKS = {
    "config.toml.j2": (tomllib.loads, check_config),
    "docker-compose.yml.j2": (yaml.safe_load, check_compose),
    "pgbackrest.conf.j2": (parse_ini, check_pgbackrest_conf),
}
# Templates whose render the compose engine must also accept.
ENGINE_CHECKED = {"docker-compose.yml.j2"}
# Template sources no parser here reads, each with the gate that judges its
# output instead. Every source still renders under every scenario, so an
# undefined variable fails; a source in neither mapping fails the gate,
# because rendering alone proves nothing about an output nobody parses.
EXEMPT = {
    "Caddyfile.plain": "check_caddyfiles.py equivalence",
    "Caddyfile.production.j2": "check_caddyfiles.py validate",
    "markpost.caddy.j2": "check_caddyfiles.py validate adapts it; the host gateway's caddy validates it at deploy time",
}


def engine_accepts(rendered: str, fail) -> None:
    """`docker compose config -q` on a rendered compose file, read from stdin."""
    if shutil.which("docker") is None:
        print("[ansible-templates] docker unavailable, skipping the compose engine check", file=sys.stderr)
        # A local run without docker skips; CI must not pass on a skipped check.
        if os.environ.get("CI"):
            fail("CI requires docker for the compose engine check")
        return
    result = subprocess.run(
        ["docker", "compose", "-f", "-", "config", "--quiet"],
        input=rendered,
        capture_output=True,
        text=True,
    )
    if result.returncode:
        fail(f"rendered compose rejected by `docker compose config`: {result.stderr.strip()}")


def main() -> int:
    root = Path(
        subprocess.run(
            ["git", "rev-parse", "--show-toplevel"],
            capture_output=True,
            text=True,
            check=True,
        ).stdout.strip()
    )
    templates = root / "devops" / "ansible" / "templates"
    # Every source is a template: the playbook renders Caddyfile.plain too.
    sources = sorted(path for path in templates.iterdir() if path.is_file())

    env = jinja2.Environment(loader=jinja2.FileSystemLoader(templates), **JINJA_KWARGS)

    failures: list[str] = []
    for path in sources:
        parse, check = CHECKS.get(path.name, (None, None))
        if parse is None and path.name not in EXEMPT:
            failures.append(f"{path.name}: neither in CHECKS nor in EXEMPT — a template nobody parses passes for free")
            continue
        for label, overrides in SCENARIOS.items():

            def fail(msg: str, *, _p=path.name, _l=label) -> None:
                failures.append(f"{_p} [{_l}]: {msg}")

            try:
                rendered = env.get_template(path.name).render(BASE_VARS | overrides)
            except jinja2.UndefinedError as exc:
                fail(f"undefined variable: {exc.message}")
                continue

            # An EXEMPT source stops here: another gate judges its output.
            if parse is None:
                continue
            try:
                doc = parse(rendered)
            except Exception as exc:
                fail(f"rendered output does not parse: {exc}")
                continue
            check(doc, BASE_VARS | overrides, fail)
            if path.name in ENGINE_CHECKED:
                engine_accepts(rendered, fail)

    if failures:
        print("ERROR: ansible template render check failed", file=sys.stderr)
        for f in failures:
            print(f"  {f}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
