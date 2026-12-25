#!/usr/bin/env python3
"""Check markpost's Grafana files against what the platform's Grafana accepts.

The files under devops/ansible/files/grafana are read by a Grafana this repo
does not run. Its file provisioning has no dry run, it reads the shared tree in
one pass (a file it cannot parse stops Grafana at startup, for every project
on it) and it drops a key it does not know without a word. So the tree is
checked at two levels, both before devops/ansible/grafana-tenant.yml pushes
anything:

  static (default)   the files alone: the layout, the keys Grafana 13.2.1
                     reads, this project's namespace (the markpost folder,
                     markpost-* uids), the datasource uids the platform
                     pins, and the queries themselves — each metric held
                     against the backend's inventory, docs/metrics.md,
                     service.name pinned in every one of them, and every
                     logs query of a type its plugin reads. Needs PyYAML
                     and no Grafana;
                     scripts/check_grafana_files_test.py runs it in CI.
  --smoke --image    a throwaway Grafana, started on the tree from the image
                     the platform runs: Grafana boots on it and loaded exactly
                     what the repo declares. The playbook runs this on hs1
                     before it writes there.

Exit codes: 0 passed, 1 findings (each printed), 2 invalid usage or the smoke
could not run.
"""

from __future__ import annotations

import argparse
import base64
from collections.abc import Iterator
from contextlib import contextmanager
from dataclasses import dataclass, field
import json
import os
import re
import secrets
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen

import yaml

REPO_ROOT = Path(__file__).resolve().parents[1]
TREE = REPO_ROOT / "devops/ansible/files/grafana/provisioning"
CONTAINER_TREE = "/etc/grafana/provisioning"

TENANT = "markpost"
PROVIDER = f"dashboards/{TENANT}.yml"
RULES = f"alerting/{TENANT}-rules.yaml"

# Grafana rejects a uid outside this shape (util.UIDRegex); the prefix keeps
# this project's uids from meeting another project's on the shared instance.
UID = re.compile(rf"{TENANT}-[a-z0-9]+(?:-[a-z0-9]+)*")

# The uids the platform pins its datasources to, by the plugin id Grafana
# resolves each to. Anything else names a data source that does not exist.
DATASOURCE_TYPES = {
    "victoria-metrics": "prometheus",
    "victoria-logs": "victoriametrics-logs-datasource",
    "jaeger": "jaeger",
}
EXPRESSION_UID = "__expr__"

# Every instrument the backend emits, generated from its code by
# backend/tools/metricsdoc. A query that names a metric outside it selects no
# series — and absent_over_time on such a name never stops firing. The playbook
# copies the inventory beside this script for the smoke on hs1.
INVENTORY = REPO_ROOT / "docs/metrics.md"
INVENTORY_ROW = re.compile(r"^\|\s*`([a-z0-9_.]+)`", re.M)
# A dotted lowercase name that a query follows with a selector or a call, and
# the metric label_values takes as its first argument.
METRIC_IN_QUERY = re.compile(r"(?<![\w.])([a-z][a-z0-9_]*(?:\.[a-z0-9_]+)+)(?=\s*[({])")
LABEL_VALUES_METRIC = re.compile(r"\blabel_values\(\s*([a-z][a-z0-9_]*(?:\.[a-z0-9_]+)+)")
# The series a histogram exposes in the store, beyond its own name.
HISTOGRAM_SERIES = re.compile(r"_(?:bucket|count|sum)$")

# Keys of Grafana 13.2.1's schemas (pkg/services/provisioning, with the
# alerting types of the grafana/alerting module it vendors). The decoder
# ignores an unknown key, so a typo silently drops the setting.
PROVIDER_FILE_KEYS = frozenset({"apiVersion", "providers"})
PROVIDER_KEYS = frozenset(
    {
        "name",
        "type",
        "orgId",
        "folder",
        "folderUid",
        "editable",
        "options",
        "disableDeletion",
        "updateIntervalSeconds",
        "allowUiUpdates",
    }
)
OPTION_KEYS = frozenset({"path", "foldersFromFilesStructure"})
RULE_FILE_KEYS = frozenset({"apiVersion", "groups", "deleteRules"})
# Alert delivery is the platform's: one contact point and one root policy that
# every project shares. A rules file that carries any of these overwrites them.
DELIVERY_FILE_KEYS = frozenset(
    {
        "contactPoints",
        "deleteContactPoints",
        "policies",
        "resetPolicies",
        "muteTimes",
        "deleteMuteTimes",
        "templates",
        "deleteTemplates",
    }
)
GROUP_KEYS = frozenset({"orgId", "name", "folder", "interval", "rules"})
RULE_KEYS = frozenset(
    {
        "uid",
        "title",
        "condition",
        "data",
        "dashboardUid",
        "panelId",
        "noDataState",
        "execErrState",
        "for",
        "keepFiringFor",
        "missing_series_evals_to_resolve",
        "annotations",
        "labels",
        "isPaused",
        "record",
    }
)
QUERY_KEYS = frozenset({"refId", "queryType", "relativeTimeRange", "datasourceUid", "model"})
DROPPED = "(Grafana drops it silently)"
DOLLAR = "contains a dollar, which Grafana replaces with an environment variable ($$ is a literal dollar)"

SMOKE_MEMORY = "384m"
SMOKE_BOOT_TIMEOUT = 180
SMOKE_SETTLE = 60
# The smoke adds one Grafana to the host for under a minute.
MIN_HOST_AVAILABLE_MIB = 512


@dataclass
class Expected:
    """What Grafana must hold once it has read the tree."""

    dashboards: dict[str, str] = field(default_factory=dict)  # uid -> title
    rules: dict[str, list[str]] = field(default_factory=dict)  # group name -> rule uids


def belongs_here(rel: Path) -> bool:
    """Whether a file at `rel` (relative to the tree) is one of this project's."""
    parts = rel.parts
    return rel.as_posix() in (PROVIDER, RULES) or (
        len(parts) == 3 and parts[:2] == ("dashboards", TENANT) and rel.suffix == ".json"
    )


def unknown(config: dict, known: frozenset[str]) -> list[str]:
    return sorted(key for key in config if key not in known)


TEMPLATE_ACTION = re.compile(r"\{\{(.*?)\}\}", re.S)
QUOTED = re.compile(r'"(?:[^"\\]|\\.)*"|`[^`]*`')
OPERATOR = re.compile(r"[\w.)\]]\s*[*/]|(?<![-:!=<>])\s[+-]\s")


def arithmetic_actions(template: str) -> list[str]:
    """The {{ … }} actions of a template that use an operator Go templates lack."""
    found = []
    for inner in TEMPLATE_ACTION.findall(template):
        bare = QUOTED.sub('""', inner).strip().strip("-").strip()
        if OPERATOR.search(bare):
            found.append("{{" + inner.strip() + "}}")
    return found


UNREADABLE = object()


def load_yaml(path: Path, at: str, findings: list[str]) -> object:
    """The parsed file; UNREADABLE (after a finding) when Grafana could not read it."""
    try:
        with path.open(encoding="utf-8") as handle:
            return yaml.safe_load(handle)
    except (OSError, yaml.YAMLError) as exc:
        findings.append(f"{at}: Grafana cannot parse this file: {exc}")
        return UNREADABLE


def provider_findings(provider_config: object) -> list[str]:
    at = PROVIDER
    if provider_config is UNREADABLE:
        return []
    if provider_config is None:
        return [f"{at}: the file is empty, so Grafana would provision no dashboards"]
    if not isinstance(provider_config, dict):
        return [f"{at}: not a mapping"]
    findings = []
    if provider_config.get("apiVersion") != 1:
        findings.append(f"{at}: apiVersion must be 1")
    for key in unknown(provider_config, PROVIDER_FILE_KEYS):
        findings.append(f"{at}: unknown key {key!r} {DROPPED}")
    providers = provider_config.get("providers")
    if not isinstance(providers, list) or len(providers) != 1 or not isinstance(providers[0], dict):
        return findings + [f"{at}: exactly one provider is expected"]
    provider = providers[0]
    for key in unknown(provider, PROVIDER_KEYS):
        findings.append(f"{at}: provider has the unknown key {key!r} {DROPPED}")
    for key, why in (
        ("name", "it is how Grafana's log names what it provisioned"),
        ("folder", "it is the folder every markpost dashboard and rule lives in"),
    ):
        if provider.get(key) != TENANT:
            findings.append(f"{at}: provider {key} must be {TENANT!r} ({why}); found {provider.get(key)!r}")
    if provider.get("folderUid"):
        findings.append(f"{at}: provider folderUid must not be set: a rebuilt instance gives the folder a new uid")
    if provider.get("orgId", 1) != 1:
        findings.append(f"{at}: provider orgId must be 1 (the platform's only organization)")
    if provider.get("type", "file") != "file":
        findings.append(f"{at}: provider type must be file; found {provider.get('type')!r}")
    if provider.get("allowUiUpdates") is not False:
        findings.append(f"{at}: provider allowUiUpdates must be false (the files are the source of truth)")
    if provider.get("disableDeletion") is True:
        findings.append(f"{at}: provider disableDeletion must not be true")
    interval = provider.get("updateIntervalSeconds", 10)
    if not isinstance(interval, int) or interval <= 10:
        findings.append(
            f"{at}: provider updateIntervalSeconds must be greater than 10; found {interval!r}. "
            "At 10 or below Grafana watches the filesystem instead of polling, "
            "which it does not guarantee over a bind mount"
        )
    options = provider.get("options")
    if not isinstance(options, dict):
        return findings + [f"{at}: provider options must be a mapping with a path"]
    for key in unknown(options, OPTION_KEYS):
        findings.append(f"{at}: provider options has the unknown key {key!r} {DROPPED}")
    if options.get("path") != f"{CONTAINER_TREE}/dashboards/{TENANT}":
        findings.append(
            f"{at}: provider options.path must be {CONTAINER_TREE}/dashboards/{TENANT}; found {options.get('path')!r}"
        )
    if options.get("foldersFromFilesStructure") is True:
        findings.append(f"{at}: provider foldersFromFilesStructure cannot be combined with a fixed folder")
    return findings


def datasource_refs(node: object):
    """Every {type, uid} a dashboard names as a datasource, at any depth."""
    if isinstance(node, dict):
        datasource = node.get("datasource")
        if isinstance(datasource, dict) and "uid" in datasource:
            yield datasource
        for value in node.values():
            yield from datasource_refs(value)
    elif isinstance(node, list):
        for value in node:
            yield from datasource_refs(value)


def panels(node: object):
    """Every panel of a dashboard, the ones nested in a row included."""
    if isinstance(node, dict):
        if isinstance(node.get("id"), int):
            yield node
        yield from panels(node.get("panels", []))
    elif isinstance(node, list):
        for value in node:
            yield from panels(value)


def dashboard_findings(path: Path, expected: Expected) -> tuple[list[str], object]:
    """Checks one dashboard and adds a valid one to `expected.dashboards`."""
    at = f"dashboards/{TENANT}/{path.name}"
    try:
        with path.open(encoding="utf-8") as handle:
            dashboard = json.load(handle)
    except (OSError, ValueError) as exc:
        return [f"{at}: Grafana skips a dashboard it cannot read: {exc}"], None
    if not isinstance(dashboard, dict):
        return [f"{at}: not a JSON object"], None
    findings = []
    uid, title = dashboard.get("uid"), dashboard.get("title")
    titled = isinstance(title, str) and bool(title.strip())
    if not titled:
        findings.append(f"{at}: dashboard title must be a non-empty string; found {title!r}")
    if not isinstance(uid, str) or len(uid) > 40 or not UID.fullmatch(uid):
        findings.append(f"{at}: dashboard uid must be {TENANT}-<name> (at most 40 characters); found {uid!r}")
    elif uid in expected.dashboards:
        findings.append(f"{at}: dashboard uid {uid} is already used by {expected.dashboards[uid]!r}")
    elif titled and title in expected.dashboards.values():
        findings.append(f"{at}: dashboard title {title!r} is already used in the {TENANT} folder")
    elif titled:
        expected.dashboards[uid] = title
    if dashboard.get("id") is not None:
        findings.append(f"{at}: dashboard id must be null: a fixed id belongs to the instance that made it")
    if dashboard.get("orgId") not in (None, 1):
        findings.append(f"{at}: dashboard orgId must not be set; the provider's (1) applies")
    for datasource in datasource_refs(dashboard):
        uid, kind = datasource.get("uid"), datasource.get("type")
        if uid in DATASOURCE_TYPES:
            if kind != DATASOURCE_TYPES[uid]:
                findings.append(f"{at}: datasource {uid} is of type {DATASOURCE_TYPES[uid]}, not {kind!r}")
        elif datasource.get("uid") == EXPRESSION_UID or (
            isinstance(uid, str) and uid.startswith("--")
        ):
            pass
        else:
            findings.append(
                f"{at}: datasource {uid!r} is not one the platform provides {sorted(DATASOURCE_TYPES)}"
            )
    return findings, dashboard


def rules_findings(config: object, expected: Expected, dashboards: dict[str, object]) -> list[str]:
    at = RULES
    if config is UNREADABLE:
        return []
    if config is None:
        return [f"{at}: the file is empty"]
    if not isinstance(config, dict):
        return [f"{at}: not a mapping"]
    findings = []
    for key in sorted(DELIVERY_FILE_KEYS & set(config)):
        findings.append(f"{at}: {key} is the platform's to define; a project ships rules only")
    for key in unknown(config, RULE_FILE_KEYS | DELIVERY_FILE_KEYS):
        findings.append(f"{at}: unknown key {key!r} {DROPPED}")
    if config.get("apiVersion") != 1:
        findings.append(f"{at}: apiVersion must be 1")
    for entry in config.get("deleteRules") or []:
        if not isinstance(entry, dict) or not (isinstance(entry.get("uid"), str) and UID.fullmatch(entry["uid"])):
            findings.append(f"{at}: deleteRules names a rule outside the {TENANT}- namespace: {entry!r}")
        else:
            for key in unknown(entry, frozenset({"orgId", "uid"})):
                findings.append(f"{at}: deleteRules has the unknown key {key!r} {DROPPED}")
    groups = config.get("groups")
    if not isinstance(groups, list) or not groups:
        return findings + [f"{at}: groups must be a non-empty list"]
    rule_uids: set[str] = set()
    for group in groups:
        if not isinstance(group, dict):
            findings.append(f"{at}: a group is not a mapping: {group!r}")
            continue
        name = group.get("name")
        if not isinstance(name, str) or not name.strip():
            findings.append(f"{at}: a group has no name: {group!r}")
            continue
        where = f"{at}, group {name!r}"
        if "$" in name:
            findings.append(f"{where}: name {DOLLAR}")
        for key in unknown(group, GROUP_KEYS):
            findings.append(f"{where}: unknown key {key!r} {DROPPED}")
        if group.get("folder") != TENANT:
            findings.append(f"{where}: folder must be {TENANT!r} (the project's folder); found {group.get('folder')!r}")
        if group.get("orgId", 1) != 1:
            findings.append(f"{where}: orgId must be 1 (the platform's only organization)")
        if "$" in str(group.get("interval", "")):
            findings.append(f"{where}: interval {DOLLAR}")
        rules = group.get("rules")
        if not isinstance(rules, list) or not rules:
            findings.append(f"{where}: rules must be a non-empty list")
            continue
        if name in expected.rules:
            findings.append(f"{where}: two groups have this name")
            continue
        expected.rules[name] = []
        for rule in rules:
            if not isinstance(rule, dict):
                findings.append(f"{where}: a rule is not a mapping: {rule!r}")
                continue
            rule_findings(rule, name, where, dashboards, rule_uids, expected, findings)
    return findings


def rule_findings(
    rule: dict,
    group: str,
    where: str,
    dashboards: dict[str, object],
    rule_uids: set[str],
    expected: Expected,
    findings: list[str],
) -> None:
    uid = rule.get("uid")
    at = f"{where}, rule {uid!r}"
    if isinstance(uid, str):
        expected.rules[group].append(uid)
    if "notification_settings" in rule:
        findings.append(f"{at}: notification_settings is a receiver of this project's own; delivery is the platform's")
    for key in unknown(rule, RULE_KEYS | {"notification_settings"}):
        findings.append(f"{at}: unknown key {key!r} {DROPPED}")
    if not isinstance(uid, str) or len(uid) > 40 or not UID.fullmatch(uid):
        findings.append(f"{at}: uid must be {TENANT}-<name> (at most 40 characters)")
    elif uid in rule_uids:
        findings.append(f"{at}: two rules have this uid")
    else:
        rule_uids.add(uid)
    if not isinstance(rule.get("title"), str) or not rule["title"].strip():
        findings.append(f"{at}: title must be a non-empty string")
    for key in ("title", "condition", "noDataState", "execErrState", "for", "keepFiringFor"):
        if isinstance(rule.get(key), str) and "$" in rule[key].replace("$$", ""):
            findings.append(f"{at}: {key} {DOLLAR}")
    labels = rule.get("labels") or {}
    for key, value in labels.items():
        if key.startswith("grafana_"):
            findings.append(f"{at}: label {key} uses Grafana's reserved grafana_ prefix; provisioning fails on it")
        if isinstance(value, str) and "$" in value.replace("$$", ""):
            findings.append(f"{at}: label {key} {DOLLAR}")
    for key, value in (rule.get("annotations") or {}).items():
        for action in arithmetic_actions(value) if isinstance(value, str) else []:
            findings.append(
                f"{at}: annotation {key} does arithmetic in its template ({action}): a Go template has no "
                "operators. Grafana takes the file, logs \"Error in expanding template\" at every evaluation "
                "and the annotation comes out empty — do the maths in the query"
            )
    data = rule.get("data")
    if not isinstance(data, list) or not data:
        findings.append(f"{at}: data must be a non-empty list")
    else:
        ref_ids = set()
        for query in data:
            if not isinstance(query, dict):
                findings.append(f"{at}: a query is not a mapping: {query!r}")
                continue
            for key in unknown(query, QUERY_KEYS):
                findings.append(f"{at}: query {query.get('refId')!r} has the unknown key {key!r} {DROPPED}")
            if isinstance(query.get("refId"), str):
                ref_ids.add(query["refId"])
            uid = query.get("datasourceUid")
            model = query.get("model") if isinstance(query.get("model"), dict) else {}
            model_datasource = model.get("datasource")
            if uid in DATASOURCE_TYPES:
                if isinstance(model_datasource, dict) and model_datasource.get("uid") not in (None, uid):
                    findings.append(
                        f"{at}: query {query.get('refId')!r} reads {uid} but its model names {model_datasource.get('uid')!r}"
                    )
                # An expression needs no range; a data source query does, and
                # Grafana refuses the file unless from is greater than to —
                # even for an instant query, which the range does not move.
                span = query.get("relativeTimeRange")
                if not (
                    isinstance(span, dict)
                    and isinstance(span.get("from"), int)
                    and isinstance(span.get("to"), int)
                    and span["from"] > span["to"]
                ):
                    findings.append(
                        f"{at}: query {query.get('refId')!r} has relativeTimeRange {span!r}; "
                        "Grafana needs from greater than to and refuses the whole file without it"
                    )
            elif uid != EXPRESSION_UID:
                findings.append(f"{at}: query {query.get('refId')!r} names datasource {uid!r}, not one the platform provides")
        if rule.get("condition") not in ref_ids:
            findings.append(f"{at}: condition names a query that is not in data")
    dashboard_uid = rule.get("dashboardUid")
    if dashboard_uid is not None and dashboard_uid not in dashboards:
        findings.append(f"{at}: dashboardUid names a dashboard this tree does not hold: {dashboard_uid!r}")
    panel_id = rule.get("panelId")
    if panel_id is not None:
        ids = {panel.get("id") for panel in panels(dashboards.get(dashboard_uid))}
        if panel_id not in ids:
            findings.append(f"{at}: panelId {panel_id} is not a panel of the dashboard {dashboard_uid!r}")


def inventory_path() -> Path | None:
    """Where the backend's inventory is: the repo's, or the copy beside this script."""
    beside = Path(__file__).resolve().parent / INVENTORY.name
    return INVENTORY if INVENTORY.is_file() else beside if beside.is_file() else None


def emitted_metrics() -> frozenset[str] | None:
    """The instrument names the inventory lists; None when it is nowhere to read."""
    path = inventory_path()
    if path is None:
        return None
    return frozenset(INVENTORY_ROW.findall(path.read_text(encoding="utf-8")))


# Where a dashboard or a rules file keeps a query: a target's expr, and a
# template variable's definition and query (the latter itself a mapping).
EXPRESSION_KEYS = frozenset({"expr", "definition", "query"})


def expressions(node: object):
    """Every query expression in a dashboard or a rules file, at any depth."""
    if isinstance(node, dict):
        for key, value in node.items():
            if key in EXPRESSION_KEYS:
                if isinstance(value, str):
                    yield value
                    continue
                if isinstance(value, dict) and isinstance(value.get("query"), str):
                    yield value["query"]
                    value = {name: inner for name, inner in value.items() if name != "query"}
            yield from expressions(value)
    elif isinstance(node, list):
        for value in node:
            yield from expressions(value)


def unemitted_findings(node: object, at: str, emitted: frozenset[str]) -> list[str]:
    """A finding per metric the queries in `node` name and the backend does not emit."""
    return [
        f"{at}: a query names {name!r}, which the backend does not emit — it selects no series "
        f"(docs/{INVENTORY.name})"
        for expr in expressions(node)
        for name in sorted(set(METRIC_IN_QUERY.findall(expr) + LABEL_VALUES_METRIC.findall(expr)))
        if HISTOGRAM_SERIES.sub("", name) not in emitted
    ]


def unpinned_findings(node: object, at: str) -> list[str]:
    """A finding per query that does not pin service.name.

    The store is shared: another project's series carry the same
    deployment.environment.name values, so a query that selects by environment
    alone reads that project's data as this one's.
    """
    return [
        f"{at}: a query does not pin service.name — the store holds other projects' series "
        "under the same deployment.environment.name values"
        for expr in expressions(node)
        if "service.name" not in expr
    ]


# The query types the logs datasource plugin reads (pkg/plugin/query.go of the
# plugin, 0.32.0 on the platform). A stats pipe under any other value is
# answered as a logs query — string frames, which every expression over them
# rejects — and nothing says so until the rule fails to evaluate.
LOGS = "victoria-logs"
LOGS_QUERY_TYPES = frozenset({"instant", "stats", "statsRange", "hits"})


def logs_queries(node: object):
    """Every query against the logs datasource in a dashboard or a rules file, at any depth."""
    if isinstance(node, dict):
        datasource = node.get("datasource")
        if isinstance(node.get("expr"), str) and (
            node.get("datasourceUid") == LOGS or (isinstance(datasource, dict) and datasource.get("uid") == LOGS)
        ):
            yield node
        yield from (query for value in node.values() for query in logs_queries(value))
    elif isinstance(node, list):
        for value in node:
            yield from logs_queries(value)


def logs_query_type_findings(node: object, at: str) -> list[str]:
    """A finding per logs query whose queryType the plugin does not read."""
    return [
        f"{at}: a logs query has queryType {query.get('queryType')!r}; the plugin reads only "
        f"{sorted(LOGS_QUERY_TYPES)} — under any other value a stats pipe is answered as a logs "
        "query, and the expressions reject its frames"
        for query in logs_queries(node)
        if query.get("queryType") not in LOGS_QUERY_TYPES
    ]


def check_tree(tree: Path) -> tuple[list[str], Expected]:
    """The static check. Returns what Grafana must hold too, findings or not."""
    expected = Expected()
    findings = [
        f"{rel}: not one of this project's files ({PROVIDER}, dashboards/{TENANT}/*.json, {RULES})"
        for rel in sorted(path.relative_to(tree) for path in tree.rglob("*") if path.is_file())
        if not belongs_here(rel)
    ]
    findings += provider_findings(load_yaml(tree / PROVIDER, PROVIDER, findings))
    emitted = emitted_metrics()
    if emitted is None:
        findings.append(
            f"docs/{INVENTORY.name}: the backend's metric inventory is nowhere to read, "
            "so no query could be checked against it"
        )
    dashboards: dict[str, object] = {}
    for path in sorted((tree / "dashboards" / TENANT).glob("*.json")):
        more, dashboard = dashboard_findings(path, expected)
        findings += more
        if isinstance(dashboard, dict) and isinstance(dashboard.get("uid"), str):
            dashboards[dashboard["uid"]] = dashboard
        if emitted is not None:
            findings += unemitted_findings(dashboard, f"dashboards/{TENANT}/{path.name}", emitted)
        findings += unpinned_findings(dashboard, f"dashboards/{TENANT}/{path.name}")
        findings += logs_query_type_findings(dashboard, f"dashboards/{TENANT}/{path.name}")
    config = load_yaml(tree / RULES, RULES, findings)
    findings += rules_findings(config, expected, dashboards)
    if emitted is not None:
        findings += unemitted_findings(config, RULES, emitted)
    findings += unpinned_findings(config, RULES)
    findings += logs_query_type_findings(config, RULES)
    if not findings and (not expected.dashboards or not any(expected.rules.values())):
        findings.append("the tree holds no dashboard or rule Grafana could load")
    return findings, expected


# ---- the smoke ----------------------------------------------------------------
# The directories the image ships under /etc/grafana/provisioning. One that is
# missing costs an error line in Grafana's log; an empty one costs nothing. So
# the copy the smoke mounts gets the ones the tree lacks, and only error lines
# about the tree itself are left to read.
PROVISIONING_DIRS = ("access-control", "alerting", "dashboards", "datasources", "notifiers", "plugins")
# What Grafana logs when it refuses the alerting files. It says so within
# seconds, and only gives up on starting minutes later.
REFUSED = 'msg="Failed to provision alerting"'


def docker(*args: str, password: str | None = None) -> subprocess.CompletedProcess:
    # With a password, it rides the process environment — for a `run --env
    # NAME` that takes the value from there — and never a command line.
    environment = dict(os.environ, GF_SECURITY_ADMIN_PASSWORD=password) if password else None
    return subprocess.run(["docker", *args], capture_output=True, text=True, env=environment)


def host_available_mib() -> int | None:
    try:
        with open("/proc/meminfo", encoding="utf-8") as handle:
            for line in handle:
                if line.startswith("MemAvailable:"):
                    return int(line.split()[1]) // 1024
    except (OSError, ValueError):
        pass
    return None


def log_tail(name: str, message: str) -> str:
    """Grafana's error lines, the ones about provisioning first."""
    log = docker("logs", "--tail", "300", name)
    lines = [
        line
        for line in (log.stdout + log.stderr).splitlines()
        if "level=error" in line or "level=warn" in line
    ]
    cause = [line for line in lines if "provisioning" in line and "backgroundsvcs" not in line]
    rest = [line for line in lines if line not in cause and "backgroundsvcs" not in line]
    return message + "".join(f"\n  {line[:600]}" for line in (cause + rest)[:8])


@contextmanager
def scratch_copy(tree: Path) -> Iterator[Path]:
    """A copy of `tree` the container can read, removed afterwards."""
    scratch = Path(tempfile.mkdtemp(prefix=f"{TENANT}-grafana-smoke-"))
    try:
        copy = scratch / "provisioning"
        shutil.copytree(tree, copy)
        for name in PROVISIONING_DIRS:
            (copy / name).mkdir(exist_ok=True)
        # What the push writes, and what the image's uid 472 needs to read it.
        copy.chmod(0o755)
        for path in copy.rglob("*"):
            path.chmod(0o755 if path.is_dir() else 0o644)
        yield copy
    finally:
        shutil.rmtree(scratch, ignore_errors=True)


def smoke(tree: Path, image: str, expected: Expected) -> list[str]:
    """Starts Grafana on `tree`, asks it what it holds, and removes it."""
    if shutil.which("docker") is None:
        print("docker is not installed here, so the smoke cannot run", file=sys.stderr)
        sys.exit(2)
    available = host_available_mib()
    if available is not None and available < MIN_HOST_AVAILABLE_MIB:
        print(
            f"the host has {available} MiB of memory available; the smoke needs {MIN_HOST_AVAILABLE_MIB} MiB and did not run",
            file=sys.stderr,
        )
        sys.exit(2)
    name = f"grafana-smoke-{TENANT}-{secrets.token_hex(4)}"
    password = secrets.token_urlsafe(24)
    with scratch_copy(tree) as copy:
        started = docker(
            "run",
            "--detach",
            "--pull",
            "never",
            "--name",
            name,
            f"--memory={SMOKE_MEMORY}",
            "--publish",
            "127.0.0.1::3000",
            "--volume",
            f"{copy}:{CONTAINER_TREE}:ro",
            "--env",
            "GF_SECURITY_ADMIN_USER=smoke",
            "--env",
            # By name only: the value goes with the process environment, not
            # on a command line.
            "GF_SECURITY_ADMIN_PASSWORD",
            "--env",
            "GF_ANALYTICS_REPORTING_ENABLED=false",
            "--env",
            "GF_ANALYTICS_CHECK_FOR_UPDATES=false",
            "--env",
            "GF_ANALYTICS_CHECK_FOR_PLUGIN_UPDATES=false",
            image,
            password=password,
        )
        if started.returncode != 0:
            print(f"could not start {image}: {started.stderr.strip()}", file=sys.stderr)
            sys.exit(2)
        try:
            return ask_grafana(name, password, expected)
        finally:
            docker("rm", "--force", name)


def ask_grafana(name: str, password: str, expected: Expected) -> list[str]:
    port = docker("port", name, "3000/tcp").stdout.strip().rsplit(":", 1)[-1]
    base = f"http://127.0.0.1:{port}"
    headers = {"Authorization": "Basic " + base64.b64encode(f"smoke:{password}".encode()).decode()}

    def get(path: str):
        try:
            with urlopen(Request(base + path, headers=headers), timeout=10) as response:
                return response.status, json.loads(response.read())
        except HTTPError as exc:
            return exc.code, None
        except (URLError, TimeoutError, OSError, ValueError):
            return None

    deadline = time.monotonic() + SMOKE_BOOT_TIMEOUT
    while True:
        health = get("/api/health")
        if health and health[0] == 200 and isinstance(health[1], dict) and health[1].get("database") == "ok":
            break
        if REFUSED in docker("logs", "--tail", "300", name).stdout:
            return [log_tail(name, "Grafana refused this tree:")]
        if docker("inspect", "--format", "{{.State.Running}}", name).stdout.strip() != "true":
            return [log_tail(name, "Grafana exited on this tree:")]
        if time.monotonic() > deadline:
            return [log_tail(name, f"Grafana did not answer /api/health within {SMOKE_BOOT_TIMEOUT} seconds:")]
        time.sleep(2)

    # Dashboards are provisioned in the background, moments after the API is up.
    deadline = time.monotonic() + SMOKE_SETTLE
    while True:
        findings = compare(get, expected)
        if not findings:
            return []
        if time.monotonic() > deadline:
            # Why a dashboard is missing or a rule was refused, Grafana says only here.
            return findings + [log_tail(name, "Grafana's warnings and errors, latest last:")]
        time.sleep(2)


def compare(get, expected: Expected) -> list[str]:
    status, folders = get("/api/folders")
    if status != 200 or not isinstance(folders, list):
        return [f"could not list the folders (HTTP {status})"]
    titled = [folder for folder in folders if folder.get("title") == TENANT]
    if len(titled) != 1:
        return [f"Grafana holds {len(titled)} folders named {TENANT!r}; expected exactly 1"]
    findings = []
    for title in sorted({folder.get("title") for folder in folders} - {TENANT}):
        findings.append(f"Grafana also created the folder {title!r}")
    status, search = get(f"/api/search?type=dash-db&folderUIDs={titled[0]['uid']}")
    if status != 200 or not isinstance(search, list):
        return findings + [f"could not list the {TENANT} dashboards (HTTP {status})"]
    loaded = {item.get("uid"): item.get("title") for item in search}
    for uid, title in sorted(expected.dashboards.items()):
        if uid not in loaded:
            findings.append(
                f"dashboard {uid} ({title!r}) was not loaded: Grafana skips a dashboard it cannot read, and says so only in its log"
            )
        elif loaded[uid] != title:
            findings.append(f"dashboard {uid} is titled {loaded[uid]!r}, not {title!r}")
    for uid in sorted(set(loaded) - set(expected.dashboards)):
        findings.append(f"dashboard {uid} is loaded although this tree does not hold it")
    status, groups = get("/api/ruler/grafana/api/v1/rules")
    if status != 200 or not isinstance(groups, dict):
        return findings + [f"could not list the rule groups (HTTP {status})"]
    held: dict[str, list[str]] = {}
    for title, folder_groups in groups.items():
        if title != TENANT:
            findings.append(f"rules were provisioned into the folder {title!r}")
        for group in folder_groups:
            held[group["name"]] = [
                rule.get("uid") or (rule.get("grafana_alert") or {}).get("uid") for rule in group["rules"]
            ]
    for name in sorted(set(held) | set(expected.rules)):
        if held.get(name) != expected.rules.get(name):
            findings.append(
                f"rule group {name!r} holds {held.get(name)}; the tree declares {expected.rules.get(name)}"
            )
    return findings


def main() -> int:
    parser = argparse.ArgumentParser(
        description="Check markpost's Grafana files against what the platform's Grafana accepts."
    )
    parser.add_argument("--tree", type=Path, default=TREE, help="the provisioning tree to check (default: the repo's)")
    parser.add_argument(
        "--smoke", action="store_true", help="also start a throwaway Grafana on the tree and compare what it loaded"
    )
    parser.add_argument("--image", help="with --smoke: the Grafana image the platform runs")
    args = parser.parse_args()
    if args.smoke and not args.image:
        parser.error("--smoke needs --image")
    if not args.tree.is_dir():
        parser.error(f"{args.tree} is not a directory")

    findings, expected = check_tree(args.tree)
    if findings:
        for finding in findings:
            print(f"[grafana-files] {finding}")
        return 1
    rules = sum(map(len, expected.rules.values()))
    summary = f"{len(expected.dashboards)} dashboards, {rules} rules in {len(expected.rules)} groups"
    if not args.smoke:
        print(f"[grafana-files] static check passed: {summary}")
        return 0
    findings = smoke(args.tree.resolve(), args.image, expected)
    for finding in findings:
        print(f"[grafana-files] {finding}")
    if not findings:
        print(f"[grafana-files] smoke passed: Grafana loaded exactly {summary}")
    return 1 if findings else 0


if __name__ == "__main__":
    sys.exit(main())
