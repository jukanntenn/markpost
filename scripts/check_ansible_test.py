#!/usr/bin/env python3
"""Unit tests for scripts/check_ansible.py (stdlib unittest + PyYAML).

Hermetic: every case builds a small inventory or playbook in a temporary
directory and changes one thing; the pure functions must name exactly that
change. The steps that run Ansible (`lint`, `vars`) need the hook's environment
and are exercised by the hook itself, over the repository's own inventory.
"""

from __future__ import annotations

import hashlib
from pathlib import Path
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).parent))

import check_ansible as check  # noqa: E402  (imports the gate's module)

HOSTS = {
    "all": {
        "hosts": {"hs1": {"ansible_host": "10.0.0.1"}},
        "children": {"dev": {"hosts": {"fn": None}}, "staging": {"hosts": {"oect": None}}},
    }
}
FACTS = {"user": "alice", "home": "/home/alice"}


def inventory_tree(root: Path, hosts: dict = HOSTS, host_vars: dict[str, dict] | None = None,
                   envs: tuple[str, ...] = ("dev", "staging"), declared: str | None = None) -> Path:
    """An inventory tree: hosts.yml, a host_vars file per entry, and each environment's vars.yml."""
    host_vars = {name: dict(FACTS) for name in ("fn", "oect", "hs1")} if host_vars is None else host_vars
    (root / "host_vars").mkdir()
    for name, facts in host_vars.items():
        check.write_vars(facts, root / "host_vars" / f"{name}.yml")
    for env in envs:
        (root / "group_vars" / env).mkdir(parents=True)
        check.write_vars({"env": env if declared is None else declared}, root / "group_vars" / env / "vars.yml")
    check.write_vars(hosts, root / "hosts.yml")
    return root


def playbook(root: Path, plays: list[dict]) -> Path:
    path = root / "play.yml"
    check.write_vars(plays, path)
    return path


class VaultPlaceholders(unittest.TestCase):
    def test_a_vault_value_loads_as_the_placeholder(self) -> None:
        with tempfile.TemporaryDirectory() as scratch:
            path = Path(scratch, "vault.yml")
            path.write_text(
                "jwt_access_signing_key: !vault |\n          $ANSIBLE_VAULT;1.1;AES256\n          623132\n"
                "db_password: !vault |\n          $ANSIBLE_VAULT;1.1;AES256\n          393837\n",
                encoding="utf-8",
            )
            self.assertEqual(
                check.read_vars(path),
                {"jwt_access_signing_key": check.PLACEHOLDER, "db_password": check.PLACEHOLDER},
            )

    def test_plain_values_survive(self) -> None:
        with tempfile.TemporaryDirectory() as scratch:
            path = Path(scratch, "vars.yml")
            path.write_text('env: dev\napp_dirs:\n  - "{{ app_path }}"\ndebug: true\n', encoding="utf-8")
            self.assertEqual(check.read_vars(path), {"env": "dev", "app_dirs": ["{{ app_path }}"], "debug": True})


class Harvest(unittest.TestCase):
    def test_every_condition_fact_and_register_is_collected(self) -> None:
        with tempfile.TemporaryDirectory() as scratch:
            path = playbook(Path(scratch), [
                {
                    "hosts": "localhost",
                    "vars": {"tgt": "{{ target | default('dev') }}", "count": 3},
                    "tasks": [
                        {"name": "a", "ansible.builtin.command": "true", "register": "ran", "changed_when": False},
                        {
                            "name": "b",
                            "when": "ran is defined",
                            "block": [
                                {"name": "c", "ansible.builtin.assert": {"that": ["tgt in ['dev']", "count > 1"]},
                                 "when": ["env == 'dev'", "archival_enabled"]},
                                {"name": "d", "ansible.builtin.set_fact": {"version": "{{ ran.stdout }}", "flag": True}},
                            ],
                        },
                    ],
                    "handlers": [{"name": "e", "ansible.builtin.shell": "true", "when": "flag | bool"}],
                }
            ])
            found = check.harvest(path)
        self.assertEqual(found.play_vars, {"tgt": "{{ target | default('dev') }}"})
        self.assertEqual(found.conditions, ["ran is defined", "env == 'dev'", "archival_enabled",
                                            "tgt in ['dev']", "count > 1", "flag | bool"])
        self.assertEqual(found.facts, {"version": "{{ ran.stdout }}"})
        self.assertEqual(found.registers, {"ran"})

    def test_an_empty_playbook_harvests_nothing(self) -> None:
        with tempfile.TemporaryDirectory() as scratch:
            found = check.harvest(playbook(Path(scratch), [{"hosts": "localhost", "tasks": []}]))
        self.assertEqual((found.play_vars, found.conditions, found.facts, found.registers), ({}, [], {}, set()))


class InventoryFindings(unittest.TestCase):
    def each_finding(self, **changes) -> list[str]:
        with tempfile.TemporaryDirectory() as scratch:
            return check.inventory_findings(inventory_tree(Path(scratch), **changes))

    def test_a_consistent_tree_has_no_findings(self) -> None:
        self.assertEqual(self.each_finding(), [])

    def test_a_host_vars_file_without_a_host(self) -> None:
        findings = self.each_finding(host_vars={"fn": FACTS, "oect": FACTS, "hs1": FACTS, "ghost": FACTS})
        self.assertEqual(findings, ["host_vars/ghost.yml matches no host in hosts.yml"])

    def test_a_host_without_host_vars(self) -> None:
        findings = self.each_finding(host_vars={"fn": FACTS, "oect": FACTS})
        self.assertEqual(findings, ["host hs1 has no host_vars/hs1.yml"])

    def test_a_host_without_user_or_home(self) -> None:
        findings = self.each_finding(host_vars={"fn": {"home": "/x"}, "oect": FACTS, "hs1": FACTS})
        self.assertEqual(findings, ["host_vars/fn.yml does not define user"])

    def test_an_environment_naming_another_env(self) -> None:
        findings = self.each_finding(declared="production")
        self.assertEqual(findings, ["group_vars/dev/vars.yml does not declare env: dev",
                                    "group_vars/staging/vars.yml does not declare env: staging"])


class Scenario(unittest.TestCase):
    def test_the_tier_follows_the_environment_list_and_the_pair(self) -> None:
        table = {(s.env, s.b2_pair): s.archival for s in check.SCENARIOS}
        self.assertEqual(
            table,
            {("dev", False): False, ("dev", True): False, ("staging", False): False, ("staging", True): True,
             ("production", False): False, ("production", True): True},
        )

    def setUp(self) -> None:
        self.expressions = check.Expressions(
            play_vars={"tgt": "{{ target | default('dev') }}"},
            conditions=["env == 'production'", "healthchecks_ping_key is defined",
                        "healthchecks_ping_url is defined and healthchecks_ping_url is search('/ping/$')"],
            facts={"archival_image_id": "{{ 1 + 1 }}"},
            registers={"controller_version"},
        )

    def tasks(self, scenario: check.Scenario) -> list[dict]:
        play = check.scenario_play(scenario, "fn", self.expressions, ["app_path"], "abc123def456")[0]
        return play["tasks"]

    def test_the_generated_tasks_depend_on_earlier_tasks_only(self) -> None:
        tasks = self.tasks(check.SCENARIOS[0])
        self.assertEqual(
            [task["name"] for task in tasks],
            ["Seed the results the harvested expressions read", "Play variables",
             "Evaluate the playbook's own facts", "Evaluate every variable and condition",
             "Assert the switches: dev without the B2 pair"],
        )
        seeded, variables, facts, evaluated = (task["ansible.builtin.set_fact"] for task in tasks[:4])
        self.assertEqual(seeded, {"controller_version": check.RESULT_SHAPE})
        self.assertEqual(variables, self.expressions.play_vars)
        self.assertEqual(facts, self.expressions.facts)
        self.assertEqual(evaluated, {
            "static_condition_0": "{{ (env == 'production') }}",
            "static_condition_1": "{{ (healthchecks_ping_key is defined) }}",
            "static_condition_2": "{{ (healthchecks_ping_url is defined and healthchecks_ping_url is search('/ping/$')) }}",
            "static_variable_0": "{{ app_path }}",
        })
        self.assertEqual(tasks[0]["ansible.builtin.set_fact"]["controller_version"]["stdout"], "")

    def test_the_switch_assertion_states_the_scenario(self) -> None:
        off = self.tasks(check.SCENARIOS[0])[-1]["ansible.builtin.assert"]["that"]
        on = self.tasks(check.SCENARIOS[5])[-1]["ansible.builtin.assert"]["that"]
        self.assertEqual(off, ["archival_enabled | bool is sameas false", "archival_image_id == 'abc123def456'"])
        self.assertEqual(on, ["archival_enabled | bool is sameas true", "archival_image_id == 'abc123def456'"])

    def test_the_ping_assertion_joins_only_a_scenario_with_the_key(self) -> None:
        with_url = self.tasks(check.SCENARIOS[6])[-1]["ansible.builtin.assert"]["that"]
        without_url = self.tasks(check.SCENARIOS[7])[-1]["ansible.builtin.assert"]["that"]
        condition = "healthchecks_ping_url is defined and healthchecks_ping_url is search('/ping/$')"
        self.assertEqual(with_url[1], f"({condition}) | bool is sameas true")
        self.assertEqual(without_url[1], f"({condition}) | bool is sameas false")
        self.assertNotIn("ping", " ".join(self.tasks(check.SCENARIOS[3])[-1]["ansible.builtin.assert"]["that"]))

    def test_the_ping_condition_must_be_exactly_one(self) -> None:
        for conditions in (["env == 'dev'"], ["a", "healthchecks_ping_url is defined", "healthchecks_ping_url == 'x'"]):
            expressions = check.Expressions({}, conditions, {}, set())
            with self.assertRaises(SystemExit), tempfile.TemporaryDirectory():
                check.scenario_play(check.SCENARIOS[6], "fn", expressions, [], "abc")


class ImageId(unittest.TestCase):
    def test_first_twelve_hex_digits_of_the_inputs_sha256(self) -> None:
        with tempfile.TemporaryDirectory() as scratch:
            tree = Path(scratch)
            for relative in check.ARCHIVAL_INPUTS:
                target = tree / relative
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes(b"FROM x\n" if relative.endswith("Dockerfile") else b"print(1)\n")
            want = hashlib.sha256(b"FROM x\nprint(1)\n").hexdigest()[:12]
            self.assertEqual(check.image_id(tree), want)


class WriteInventory(unittest.TestCase):
    def written(self, scenario: check.Scenario) -> dict[str, dict]:
        """vault → values for each environment, the shared vars, and the scenario environment's vars."""
        with tempfile.TemporaryDirectory() as scratch:
            target = Path(scratch)
            check.write_inventory(target, scenario)
            vaults = {env: check.read_vars(target / "group_vars" / env / "vault.yml") for env in check.ENVIRONMENTS}
            vaults["all"] = check.read_vars(target / "group_vars" / "all.yml")
            vaults["vars"] = check.read_vars(target / "group_vars" / scenario.env / "vars.yml")
            self.assertTrue((target / "hosts.yml").exists() and (target / "host_vars").is_dir())
            return vaults

    def pair(self, vault: dict) -> set[str]:
        return {key for key in check.B2_PAIR if vault.get(key) == check.PLACEHOLDER}

    def test_the_scenario_sets_the_pair_and_the_key_in_its_own_environment_only(self) -> None:
        full = self.written(check.SCENARIOS[6])
        self.assertEqual(self.pair(full["staging"]), set(check.B2_PAIR))
        self.assertEqual(full["staging"].get(check.HEALTHCHECKS_KEY), check.PLACEHOLDER)
        self.assertEqual(full["all"].get(check.HEALTHCHECKS_URL), "https://healthchecks.example/ping/")
        for env in ("dev", "production"):
            # An environment the scenario does not describe is copied as committed.
            self.assertEqual(full[env], check.read_vars(check.ANSIBLE / "group_vars" / env / "vault.yml"))

    def test_a_scenario_without_the_pair_leaves_no_key_behind(self) -> None:
        bare = self.written(check.SCENARIOS[2])
        self.assertEqual(self.pair(bare["staging"]), set())
        self.assertNotIn(check.HEALTHCHECKS_KEY, bare["staging"])
        self.assertNotIn(check.HEALTHCHECKS_URL, bare["all"])


if __name__ == "__main__":
    unittest.main()
