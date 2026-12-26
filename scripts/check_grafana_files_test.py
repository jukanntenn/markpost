#!/usr/bin/env python3
"""Unit tests for scripts/check_grafana_files.py (stdlib unittest + PyYAML).

Hermetic: every case builds a small provisioning tree in a temp directory and
runs the static check on it, with one defect at a time — the check must name
exactly that defect. The repo's own tree is checked too: that is what CI gates.
The smoke (a throwaway Grafana container on the real image) is opt-in through
MARKPOST_GRAFANA_SMOKE_IMAGE, because it needs Docker and the platform's image.
"""

from __future__ import annotations

import copy
import json
import os
import shutil
import sys
import tempfile
import unittest
from unittest import mock
from pathlib import Path

import yaml

sys.path.insert(0, str(Path(__file__).parent))

import check_grafana_files as check  # noqa: E402  (imports SCRIPT's module)

PROVIDER = {
    "apiVersion": 1,
    "providers": [
        {
            "name": "markpost",
            "folder": "markpost",
            "type": "file",
            "updateIntervalSeconds": 30,
            "allowUiUpdates": False,
            "options": {"path": "/etc/grafana/provisioning/dashboards/markpost"},
        }
    ],
}
DASHBOARD = {
    "uid": "markpost-web",
    "title": "markpost web",
    "id": None,
    "schemaVersion": 41,
    "version": 0,
    "panels": [
        {
            "id": 1,
            "type": "timeseries",
            "datasource": {"type": "prometheus", "uid": "victoria-metrics"},
            "targets": [],
        }
    ],
    "templating": {"list": []},
}
# $labels in an annotation is the normal place for it: Grafana reads
# annotations raw, and only the fields it interpolates must keep clear of a $.
RULE = {
    "uid": "markpost-up",
    "title": "markpost is not reporting",
    "condition": "A",
    "data": [
        {
            "refId": "A",
            "relativeTimeRange": {"from": 600, "to": 0},
            "datasourceUid": "victoria-metrics",
            "model": {
                "datasource": {"type": "prometheus", "uid": "victoria-metrics"},
                "editorMode": "code",
                "expr": 'absent_over_time(up{service.name=~"markpost(-dev|-staging)?"}[10m])',
                "instant": True,
                "refId": "A",
            },
        }
    ],
    "dashboardUid": "markpost-web",
    "panelId": 1,
    "noDataState": "OK",
    "execErrState": "Alerting",
    "for": "0m",
    "annotations": {"summary": "{{ $labels.service.name }} has gone quiet"},
    "labels": {"severity": "critical"},
}
RULES = {
    "apiVersion": 1,
    "groups": [{"orgId": 1, "name": "telemetry", "folder": "markpost", "interval": "60s", "rules": [RULE]}],
}


def rewrite(path: Path, change, load=yaml.safe_load, dump=yaml.safe_dump) -> None:
    with path.open() as handle:
        data = load(handle)
    change(data)
    with path.open("w") as handle:
        dump(data, handle)


def rule(config: dict) -> dict:
    return config["groups"][0]["rules"][0]


class StaticCheckTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.tree = Path(self.tmp.name)
        (self.tree / "dashboards/markpost").mkdir(parents=True)
        (self.tree / "alerting").mkdir()
        self.provider = self.tree / "dashboards/markpost.yml"
        self.dashboard = self.tree / "dashboards/markpost/markpost-web.json"
        self.rules = self.tree / "alerting/markpost-rules.yaml"
        self.provider.write_text(yaml.safe_dump(PROVIDER))
        self.dashboard.write_text(json.dumps(DASHBOARD))
        self.rules.write_text(yaml.safe_dump(RULES))

    def findings(self) -> list[str]:
        findings, _ = check.check_tree(self.tree)
        return findings

    def test_a_correct_tree_has_no_findings(self) -> None:
        findings, expected = check.check_tree(self.tree)
        self.assertEqual(findings, [])
        self.assertEqual(expected.dashboards, {"markpost-web": "markpost web"})
        self.assertEqual(expected.rules, {"telemetry": ["markpost-up"]})

    def test_the_repo_tree_is_what_the_playbook_pushes_and_it_is_clean(self) -> None:
        findings, _ = check.check_tree(check.TREE)
        self.assertEqual(findings, [])

    def test_each_defect_is_named(self) -> None:
        cases = [
            # what the tree holds
            ("a stray contact point file", lambda: (self.tree / "alerting/markpost-contact-points.yaml").write_text("contactPoints: []\n"), "not one of this project's files"),
            ("a datasource file", lambda: (self.tree / "datasources").mkdir() or (self.tree / "datasources/x.yaml").write_text("apiVersion: 1\n"), "not one of this project's files"),
            ("another project's provider", lambda: (self.tree / "dashboards/other.yml").write_text("apiVersion: 1\nproviders: []\n"), "not one of this project's files"),
            ("a rules file of another name", lambda: (self.tree / "alerting/rules.yml").write_text("apiVersion: 1\ngroups: []\n"), "not one of this project's files"),
            # the provider
            ("provider: folder is another", lambda: rewrite(self.provider, lambda c: c["providers"][0].__setitem__("folder", "General")), "provider folder must be 'markpost'"),
            ("provider: name is another", lambda: rewrite(self.provider, lambda c: c["providers"][0].__setitem__("name", "x")), "provider name must be 'markpost'"),
            ("provider: a pinned folderUid", lambda: rewrite(self.provider, lambda c: c["providers"][0].__setitem__("folderUid", "abc")), "folderUid must not be set"),
            ("provider: ui may edit", lambda: rewrite(self.provider, lambda c: c["providers"][0].__setitem__("allowUiUpdates", True)), "allowUiUpdates must be false"),
            ("provider: filesystem watching", lambda: rewrite(self.provider, lambda c: c["providers"][0].__setitem__("updateIntervalSeconds", 10)), "must be greater than 10"),
            ("provider: the default interval", lambda: rewrite(self.provider, lambda c: c["providers"][0].pop("updateIntervalSeconds")), "must be greater than 10"),
            ("provider: another path", lambda: rewrite(self.provider, lambda c: c["providers"][0]["options"].__setitem__("path", "/var/lib/grafana/dashboards")), "options.path must be"),
            ("provider: a mistyped key", lambda: rewrite(self.provider, lambda c: c["providers"][0].__setitem__("updateIntervalSecond", 30)), "unknown key 'updateIntervalSecond'"),
            ("provider: no providers", lambda: rewrite(self.provider, lambda c: c.__setitem__("providers", [])), "exactly one provider"),
            ("provider: not parseable", lambda: self.provider.write_text("apiVersion: 1\nproviders: [\n"), "Grafana cannot parse this file"),
            ("provider: empty", lambda: self.provider.write_text(""), "the file is empty"),
            # a dashboard
            ("dashboard: not parseable", lambda: self.dashboard.write_text("{"), "skips a dashboard it cannot read"),
            ("dashboard: uid outside the namespace", lambda: rewrite(self.dashboard, lambda d: d.__setitem__("uid", "web"), json.load, json.dump), "dashboard uid must be markpost-"),
            ("dashboard: a fixed id", lambda: rewrite(self.dashboard, lambda d: d.__setitem__("id", 7), json.load, json.dump), "id must be null"),
            ("dashboard: another org", lambda: rewrite(self.dashboard, lambda d: d.__setitem__("orgId", 2), json.load, json.dump), "orgId must not be set"),
            ("dashboard: an unknown datasource", lambda: rewrite(self.dashboard, lambda d: d["panels"][0]["datasource"].__setitem__("uid", "victoriametrics"), json.load, json.dump), "is not one the platform provides"),
            ("dashboard: a datasource of the wrong type", lambda: rewrite(self.dashboard, lambda d: d["panels"][0]["datasource"].__setitem__("type", "victoriametrics-logs-datasource"), json.load, json.dump), "is of type prometheus"),
            ("dashboard: uid used twice", lambda: (self.tree / "dashboards/markpost/copy.json").write_text(json.dumps(DASHBOARD)), "already used by"),
            (
                "dashboard: title used twice",
                lambda: (self.tree / "dashboards/markpost/other.json").write_text(
                    json.dumps(dict(DASHBOARD, uid="markpost-other"))
                ),
                "title 'markpost web' is already used",
            ),
            ("dashboard: no title", lambda: rewrite(self.dashboard, lambda d: d.__setitem__("title", " "), json.load, json.dump), "title must be a non-empty string"),
            # the rules
            ("rules: a policy", lambda: rewrite(self.rules, lambda c: c.__setitem__("policies", [])), "policies is the platform's to define"),
            ("rules: a contact point", lambda: rewrite(self.rules, lambda c: c.__setitem__("contactPoints", [])), "contactPoints is the platform's to define"),
            ("rules: a mistyped key", lambda: rewrite(self.rules, lambda c: c.__setitem__("group", [])), "unknown key 'group'"),
            ("rules: a rule names a receiver", lambda: rewrite(self.rules, lambda c: rule(c).__setitem__("notification_settings", {"receiver": "x"})), "receiver of this project's own"),
            ("rules: group in another folder", lambda: rewrite(self.rules, lambda c: c["groups"][0].__setitem__("folder", "General")), "folder must be 'markpost'"),
            ("rules: group has no name", lambda: rewrite(self.rules, lambda c: c["groups"][0].pop("name")), "a group has no name"),
            ("rules: two groups with one name", lambda: rewrite(self.rules, lambda c: c["groups"].append(copy.deepcopy(c["groups"][0]))), "two groups have this name"),
            ("rules: a group without rules", lambda: rewrite(self.rules, lambda c: c["groups"][0].__setitem__("rules", [])), "rules must be a non-empty list"),
            ("rules: no groups", lambda: rewrite(self.rules, lambda c: c.__setitem__("groups", [])), "groups must be a non-empty list"),
            ("rules: rule uid outside the namespace", lambda: rewrite(self.rules, lambda c: rule(c).__setitem__("uid", "up")), "uid must be markpost-"),
            ("rules: rule uid used twice", lambda: rewrite(self.rules, lambda c: c["groups"][0]["rules"].append(copy.deepcopy(rule(c)))), "two rules have this uid"),
            ("rules: condition names no query", lambda: rewrite(self.rules, lambda c: rule(c).__setitem__("condition", "B")), "condition names a query that is not in data"),
            ("rules: an unknown datasource", lambda: rewrite(self.rules, lambda c: rule(c)["data"][0].__setitem__("datasourceUid", "victoriametrics")), "not one the platform provides"),
            ("rules: model names another datasource", lambda: rewrite(self.rules, lambda c: rule(c)["data"][0]["model"]["datasource"].__setitem__("uid", "victoria-logs")), "but its model names"),
            ("rules: a zero time range", lambda: rewrite(self.rules, lambda c: rule(c)["data"][0].__setitem__("relativeTimeRange", {"from": 0, "to": 0})), "needs from greater than to"),
            ("rules: no time range", lambda: rewrite(self.rules, lambda c: rule(c)["data"][0].pop("relativeTimeRange")), "needs from greater than to"),
            ("rules: a range that ends after it starts", lambda: rewrite(self.rules, lambda c: rule(c)["data"][0].__setitem__("relativeTimeRange", {"from": 300, "to": 600})), "needs from greater than to"),
            ("rules: a mistyped query key", lambda: rewrite(self.rules, lambda c: rule(c)["data"][0].__setitem__("datasourceUID", "victoria-metrics")), "has the unknown key 'datasourceUID'"),
            ("rules: dashboard not in the tree", lambda: rewrite(self.rules, lambda c: rule(c).__setitem__("dashboardUid", "markpost-gone")), "a dashboard this tree does not hold"),
            ("rules: panel not in the dashboard", lambda: rewrite(self.rules, lambda c: rule(c).__setitem__("panelId", 9)), "is not a panel of the dashboard"),
            ("rules: a mistyped rule key", lambda: rewrite(self.rules, lambda c: rule(c).__setitem__("nodataState", "OK")), "unknown key 'nodataState'"),
            ("rules: a group key mistyped", lambda: rewrite(self.rules, lambda c: c["groups"][0].__setitem__("folders", "markpost")), "unknown key 'folders'"),
            ("rules: grafana's label prefix", lambda: rewrite(self.rules, lambda c: rule(c)["labels"].__setitem__("grafana_folder", "x")), "reserved grafana_ prefix"),
            ("rules: a dollar in a title", lambda: rewrite(self.rules, lambda c: rule(c).__setitem__("title", "$HOME is down")), "title contains a dollar"),
            ("rules: a dollar in a label", lambda: rewrite(self.rules, lambda c: rule(c)["labels"].__setitem__("host", "$HOSTNAME")), "label host contains a dollar"),
            (
                "rules: arithmetic in an annotation template",
                lambda: rewrite(
                    self.rules,
                    lambda c: rule(c)["annotations"].__setitem__(
                        "summary", '5xx are {{printf "%.0f" (100 * $values.A.Value)}}% of requests'
                    ),
                ),
                "annotation summary does arithmetic in its template",
            ),
            (
                "rules: arithmetic with a variable on the left",
                lambda: rewrite(
                    self.rules,
                    lambda c: rule(c)["annotations"].__setitem__("summary", "queue grew by {{ $values.B.Value - $values.A.Value }}"),
                ),
                "does arithmetic in its template",
            ),
            ("rules: deleteRules reaches outside", lambda: rewrite(self.rules, lambda c: c.__setitem__("deleteRules", [{"uid": "progress-x"}])), "outside the markpost- namespace"),
            ("rules: not parseable", lambda: self.rules.write_text("apiVersion: 1\ngroups: [\n"), "Grafana cannot parse this file"),
            (
                "rules: a metric the backend does not emit",
                lambda: rewrite(
                    self.rules,
                    lambda c: rule(c)["data"][0]["model"].__setitem__(
                        "expr", 'absent_over_time(process.runtime.go.goroutines{service.name="markpost"}[10m])'
                    ),
                ),
                "a query names 'process.runtime.go.goroutines', which the backend does not emit",
            ),
            (
                "dashboard: the same in a variable",
                lambda: rewrite(
                    self.dashboard,
                    lambda d: d["templating"].__setitem__(
                        "list",
                        [
                            {
                                "name": "env",
                                "type": "query",
                                "query": {"query": "label_values(process.runtime.go.goroutines, deployment.environment.name)"},
                            }
                        ],
                    ),
                    json.load,
                    json.dump,
                ),
                "markpost-web.json: a query names 'process.runtime.go.goroutines'",
            ),
            (
                "rules: a query that selects by environment alone",
                lambda: rewrite(
                    self.rules,
                    lambda c: rule(c)["data"][0]["model"].__setitem__(
                        "expr", 'absent_over_time(go.goroutine.count{deployment.environment.name="dev"}[10m])'
                    ),
                ),
                "a query does not pin service.name",
            ),
            (
                "dashboard: a target that selects by environment alone",
                lambda: rewrite(
                    self.dashboard,
                    lambda d: d["panels"][0].__setitem__(
                        "targets", [{"refId": "A", "expr": 'markpost.delivery.pending{deployment.environment.name=~"$env"}'}]
                    ),
                    json.load,
                    json.dump,
                ),
                "markpost-web.json: a query does not pin service.name",
            ),
            (
                "dashboard: a variable that selects by environment alone",
                lambda: rewrite(
                    self.dashboard,
                    lambda d: d["templating"].__setitem__(
                        "list",
                        [
                            {
                                "name": "env",
                                "type": "query",
                                "query": {"query": "label_values(go.goroutine.count, deployment.environment.name)"},
                            }
                        ],
                    ),
                    json.load,
                    json.dump,
                ),
                "markpost-web.json: a query does not pin service.name",
            ),
            (
                "rules: a logs query under a type the plugin does not read",
                lambda: rewrite(
                    self.rules,
                    lambda c: rule(c)["data"][0].__setitem__(
                        "model",
                        {
                            "datasource": {"type": "victoriametrics-logs-datasource", "uid": "victoria-logs"},
                            "refId": "A",
                            "expr": 'service.name:~"markpost(-dev|-staging)?" severity_text:ERROR | stats count() as n',
                            "queryType": "range",
                        },
                    ),
                ),
                "a logs query has queryType 'range'; the plugin reads only",
            ),
            (
                "dashboard: a logs target with no type at all",
                lambda: rewrite(
                    self.dashboard,
                    lambda d: d["panels"][0].__setitem__(
                        "targets",
                        [{"refId": "A", "datasource": {"type": "victoriametrics-logs-datasource", "uid": "victoria-logs"}, "expr": "_time:5m | stats count()"}],
                    ),
                    json.load,
                    json.dump,
                ),
                "markpost-web.json: a logs query has queryType None",
            ),
        ]
        for name, defect, expected in cases:
            with self.subTest(name):
                saved = {path: path.read_text() for path in (self.provider, self.dashboard, self.rules)}
                extra = set(self.tree.rglob("*"))
                defect()
                findings = self.findings()
                self.assertTrue(any(expected in finding for finding in findings), f"no finding names it; got {findings}")
                for path, text in saved.items():
                    path.write_text(text)
                # The deeper a path, the earlier it goes: a file before its new directory.
                for path in sorted(set(self.tree.rglob("*")) - extra, key=lambda p: -len(p.parts)):
                    shutil.rmtree(path) if path.is_dir() else path.unlink()

    def test_delete_rules_of_this_project_are_accepted(self) -> None:
        rewrite(self.rules, lambda c: c.__setitem__("deleteRules", [{"uid": "markpost-old"}]))
        self.assertEqual(self.findings(), [])

    def test_a_paused_rule_is_a_rule(self) -> None:
        rewrite(self.rules, lambda c: rule(c).__setitem__("isPaused", True))
        self.assertEqual(self.findings(), [])

    def test_a_logs_query_of_a_type_the_plugin_reads_passes(self) -> None:
        logs = {"type": "victoriametrics-logs-datasource", "uid": "victoria-logs"}

        def a_stats_query(config: dict) -> None:
            query = rule(config)["data"][0]
            query["datasourceUid"] = "victoria-logs"
            query["model"] = {"datasource": logs, "refId": "A", "expr": 'service.name:"markpost" | stats count() as n', "queryType": "stats"}

        rewrite(self.rules, a_stats_query)
        rewrite(
            self.dashboard,
            lambda d: d["panels"][0].__setitem__(
                "targets", [{"refId": "A", "datasource": logs, "expr": 'service.name:"markpost" | stats by (_time:1m) count()', "queryType": "statsRange"}]
            ),
            json.load,
            json.dump,
        )
        self.assertEqual(self.findings(), [])

    def test_a_histogram_is_inventoried_once_and_its_series_all_pass(self) -> None:
        emitted = check.emitted_metrics()
        self.assertIsNotNone(emitted)
        self.assertIn("go.goroutine.count", emitted)
        for name in ("bucket", "count", "sum"):
            series = f"http.server.request.duration_{name}"
            self.assertEqual(check.unemitted_findings({"expr": f'rate({series}{{job="x"}}[5m])'}, "at", emitted), [])
        self.assertEqual(
            check.unemitted_findings({"expr": "label_values(go.goroutine.count, deployment.environment.name)"}, "at", emitted),
            [],
        )

    def test_a_missing_inventory_fails_the_check(self) -> None:
        with mock.patch.object(check, "inventory_path", return_value=None):
            self.assertTrue(any("inventory is nowhere to read" in finding for finding in self.findings()))


class SmokeTest(unittest.TestCase):
    @unittest.skipUnless(
        os.environ.get("MARKPOST_GRAFANA_SMOKE_IMAGE"),
        "set MARKPOST_GRAFANA_SMOKE_IMAGE to the platform's Grafana image to run the smoke",
    )
    def test_the_platform_image_loads_exactly_the_repo_tree(self) -> None:
        findings, expected = check.check_tree(check.TREE)
        self.assertEqual(findings, [])
        self.assertEqual(check.smoke(check.TREE, os.environ["MARKPOST_GRAFANA_SMOKE_IMAGE"], expected), [])


if __name__ == "__main__":
    unittest.main()
