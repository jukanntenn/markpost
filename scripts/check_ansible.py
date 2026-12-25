#!/usr/bin/env python3
"""Checks over the Ansible deployment in devops/ansible.

prek pre-commit hooks, all in the lint group:

  ansible-lint    `check_ansible.py lint` — ansible-lint over devops/ansible:
                  its own rules, the yamllint configuration, and
                  `ansible-playbook --syntax-check` over every playbook.
  ansible-static  `check_ansible.py vars inventory`:
     vars        a generated playbook per scenario, run by ansible-playbook
                 against `connection: local` on a throwaway copy of the
                 inventory in which every !vault value is a placeholder. It
                 asserts that every variable in group_vars/all.yml and the
                 scenario environment's vars.yml evaluates, that every `when:`,
                 `assert` and `set_fact` expression in deploy.yml evaluates,
                 that each switch has the value its scenario demands, and that
                 archival_image_id is the sha256 of its two build inputs.
     inventory   every host in hosts.yml has a host_vars file defining `user`
                 and `home`, no host_vars file is orphaned, and each
                 environment's vars.yml names its own env.

Why `vars` exists: `--syntax-check` parses and the template gate renders
templates, and neither looks at what a playbook computes between tasks. An
image-id expression that was not valid Jinja reached a pull request unnoticed,
and the conditions that decide whether a tier runs were first evaluated on a
deploy that had already reached a host.

The hooks' prek-managed environment supplies ansible-playbook and ansible-lint,
so a missing binary is an error here, never a skip: a check that passes for
want of a tool passes hollow.
"""

from __future__ import annotations

import argparse
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

import yaml

ROOT = Path(__file__).resolve().parent.parent
ANSIBLE = ROOT / "devops" / "ansible"
DEPLOY = ANSIBLE / "deploy.yml"
ENVIRONMENTS = ("dev", "staging", "production")
# The environments that may run the archival tier; dev renders the stock
# postgres service whatever its vault holds.
RELEASE_ENVIRONMENTS = ("staging", "production")
ARCHIVAL_SWITCH = "archival_enabled"
B2_PAIR = ("b2_repo_key_id", "b2_repo_app_key")
HEALTHCHECKS_KEY = "healthchecks_ping_key"
HEALTHCHECKS_URL = "healthchecks_ping_url"
# The two inputs whose bytes name the archival image; deploy.yml reads them
# under playbook_dir, so the generated playbook gets this directory beside it.
ARCHIVAL_INPUTS = ("files/postgres-archival.Dockerfile", "files/backup.py")
ARCHIVAL_IMAGE_ID = "archival_image_id"
PLACEHOLDER = "<vault>"
HOST_FACTS = ("user", "home")
# What a module result looks like to an expression that reads one: the
# harvested expressions name results no task produced on this run.
RESULT_SHAPE = {"rc": 0, "stdout": "", "stderr": "", "changed": False, "failed": False, "skipped": False}


@dataclass(frozen=True)
class Scenario:
    """One inventory state: an environment, its archival tier, its ping key."""

    name: str
    env: str
    b2_pair: bool
    ping_key: bool = False
    ping_url: bool = False

    @property
    def archival(self) -> bool:
        """The truth table: the tier follows the environment list and the pair."""
        return self.env in RELEASE_ENVIRONMENTS and self.b2_pair


SCENARIOS = (
    Scenario("dev without the B2 pair", "dev", b2_pair=False),
    Scenario("dev with the B2 pair", "dev", b2_pair=True),
    Scenario("staging without the B2 pair", "staging", b2_pair=False),
    Scenario("staging with the B2 pair", "staging", b2_pair=True),
    Scenario("production without the B2 pair", "production", b2_pair=False),
    Scenario("production with the B2 pair", "production", b2_pair=True),
    Scenario("staging with the ping key and its URL", "staging", b2_pair=True, ping_key=True, ping_url=True),
    Scenario("staging with the ping key and no URL", "staging", b2_pair=True, ping_key=True),
)


class _VaultLoader(yaml.SafeLoader):
    """Reads a vars file with each `!vault` value as the placeholder."""


_VaultLoader.add_constructor("!vault", lambda _loader, _node: PLACEHOLDER)


def read_vars(path: Path) -> dict:
    """A YAML file as a mapping; vaulted values are the placeholder."""
    with path.open(encoding="utf-8") as handle:
        return yaml.load(handle, Loader=_VaultLoader) or {}


def write_vars(data: dict, path: Path) -> None:
    path.write_text(yaml.safe_dump(data, sort_keys=False, width=1000), encoding="utf-8")


def require(hook: str, *binaries: str) -> None:
    """Fail when a binary the hook's prek-managed environment should carry is absent."""
    missing = [name for name in binaries if shutil.which(name) is None]
    if missing:
        sys.exit(
            f"[check_ansible] {', '.join(missing)} not found: run through prek "
            f"(prek run {hook} --all-files), which installs it"
        )


def lint() -> int:
    """ansible-lint over devops/ansible; it includes the playbooks' syntax check."""
    require("ansible-lint", "ansible-lint")
    # ansible.cfg lists vault identities backed by avpm, present only where it
    # is installed, and ansible refuses to start when one is missing. Nothing
    # here decrypts, so any non-empty file stands in for the password.
    with tempfile.TemporaryDirectory() as scratch:
        identity = Path(scratch) / "vault-identity"
        identity.write_text("check_ansible.py\n", encoding="utf-8")
        env = dict(os.environ, ANSIBLE_VAULT_IDENTITY_LIST=f"check_ansible@{identity}")
        result = subprocess.run(
            ["ansible-lint", "--offline", "-f", "pep8", str(ANSIBLE)],
            cwd=ROOT, env=env, capture_output=True, text=True,
        )
    if result.returncode:
        print(result.stdout.strip())
        print(result.stderr.strip()[-2000:], file=sys.stderr)
        return 1
    print("[ansible-lint] passed")
    return 0


# ---- inventory ----


def environments(tree: Path) -> dict[str, list[str]]:
    """Environment name → its hosts, as the tree's hosts.yml declares them."""
    top = read_vars(tree / "hosts.yml")["all"]
    return {name: list(group.get("hosts", {})) for name, group in top.get("children", {}).items()}


def inventory_findings(tree: Path = ANSIBLE) -> list[str]:
    """Where the inventory and its host_vars disagree, one line each."""
    findings: list[str] = []
    groups = environments(tree)
    hosts = set(read_vars(tree / "hosts.yml")["all"].get("hosts", {}))
    for members in groups.values():
        hosts.update(members)
    declared = {path.stem for path in (tree / "host_vars").glob("*.yml")}
    findings += [f"host_vars/{name}.yml matches no host in hosts.yml" for name in sorted(declared - hosts)]
    findings += [f"host {name} has no host_vars/{name}.yml" for name in sorted(hosts - declared)]
    for name in sorted(hosts & declared):
        facts = read_vars(tree / "host_vars" / f"{name}.yml")
        missing = [fact for fact in HOST_FACTS if fact not in facts]
        if missing:
            findings.append(f"host_vars/{name}.yml does not define {', '.join(missing)}")
    for env, members in groups.items():
        if not members:
            findings.append(f"group {env} has no host")
        if read_vars(tree / "group_vars" / env / "vars.yml").get("env") != env:
            findings.append(f"group_vars/{env}/vars.yml does not declare env: {env}")
    return findings


def inventory() -> int:
    findings = inventory_findings()
    for finding in findings:
        print(f"  {finding}", file=sys.stderr)
    if findings:
        print(f"[ansible-static] inventory: {len(findings)} finding(s)", file=sys.stderr)
        return 1
    print("[ansible-static] inventory: consistent")
    return 0


# ---- vars ----


@dataclass
class Expressions:
    """What a playbook computes outside its modules."""

    play_vars: dict[str, str]
    conditions: list[str]
    facts: dict[str, str]
    registers: set[str]


def _lines(value) -> list[str]:
    if value is None:
        return []
    return [value] if isinstance(value, str) else list(value)


def harvest(playbook: Path) -> Expressions:
    """Every play variable, condition, fact value and registered result."""
    found = Expressions(play_vars={}, conditions=[], facts={}, registers=set())

    def take(task: dict) -> None:
        if "register" in task:
            found.registers.add(task["register"])
        found.conditions += _lines(task.get("when"))
        for name in ("assert", "ansible.builtin.assert"):
            if name in task:
                found.conditions += _lines(task[name].get("that"))
        for name in ("set_fact", "ansible.builtin.set_fact"):
            if name in task:
                found.facts.update({k: v for k, v in task[name].items() if isinstance(v, str)})

    def walk(tasks) -> None:
        for task in tasks or []:
            take(task)
            for section in ("block", "rescue", "always"):
                if section in task:
                    walk(task[section])

    for play in read_vars(playbook):
        found.play_vars.update({k: v for k, v in (play.get("vars") or {}).items() if isinstance(v, str)})
        walk(play.get("tasks"))
        walk(play.get("handlers"))
    return found


def image_id(tree: Path = ANSIBLE) -> str:
    """The archival image's id: sha256 of its inputs' bytes, first twelve hex digits."""
    digest = hashlib.sha256()
    for relative in ARCHIVAL_INPUTS:
        digest.update((tree / relative).read_bytes())
    return digest.hexdigest()[:12]


def scenario_play(
    scenario: Scenario, host: str, expressions: Expressions, variables: list[str], image: str
) -> list[dict]:
    """The one generated play that states a scenario's expectations."""
    ping = [condition for condition in expressions.conditions if HEALTHCHECKS_URL in condition]
    if len(ping) != 1:
        raise SystemExit(
            f"[check_ansible] deploy.yml states {len(ping)} conditions on {HEALTHCHECKS_URL}; expected the one assert"
        )

    evaluate: dict[str, str] = {}
    for index, condition in enumerate(expressions.conditions):
        evaluate[f"static_condition_{index}"] = condition if "{{" in condition else "{{ (" + condition + ") }}"
    for index, name in enumerate(variables):
        evaluate[f"static_variable_{index}"] = "{{ " + name + " }}"

    switches = {ARCHIVAL_SWITCH: scenario.archival}
    that = [f"{name} | bool is sameas {'true' if want else 'false'}" for name, want in switches.items()]
    if scenario.ping_key:
        that.append(f"({ping[0]}) | bool is sameas {'true' if scenario.ping_url else 'false'}")
    that.append(f"{ARCHIVAL_IMAGE_ID} == '{image}'")

    def set_fact(name: str, mapping: dict) -> dict:
        return {"name": name, "ansible.builtin.set_fact": mapping}

    # One task per stage, in dependency order: a set_fact templates its keys
    # against what earlier tasks established, never against each other.
    tasks = [set_fact("Seed the results the harvested expressions read",
                      {name: dict(RESULT_SHAPE) for name in sorted(expressions.registers)})]
    if expressions.play_vars:
        tasks.append(set_fact("Play variables", expressions.play_vars))
    # Under their own names: a later expression or assert may read the fact.
    if expressions.facts:
        tasks.append(set_fact("Evaluate the playbook's own facts", expressions.facts))
    tasks.append(set_fact("Evaluate every variable and condition", evaluate))
    tasks.append({"name": f"Assert the switches: {scenario.name}",
                  "ansible.builtin.assert": {"that": that, "quiet": True}})
    return [{"hosts": host, "connection": "local", "gather_facts": False, "tasks": tasks}]


def write_inventory(target: Path, scenario: Scenario) -> None:
    """The committed inventory, with the scenario's tier and ping key set."""
    shutil.copy(ANSIBLE / "hosts.yml", target / "hosts.yml")
    shutil.copytree(ANSIBLE / "host_vars", target / "host_vars")
    (target / "group_vars").mkdir()
    # The ping URL's home is the shared file: a scenario without it is one
    # where the line is gone from there.
    shared = read_vars(ANSIBLE / "group_vars" / "all.yml")
    if scenario.ping_url:
        shared[HEALTHCHECKS_URL] = "https://healthchecks.example/ping/"
    else:
        shared.pop(HEALTHCHECKS_URL, None)
    write_vars(shared, target / "group_vars" / "all.yml")
    for env in ENVIRONMENTS:
        (target / "group_vars" / env).mkdir()
        variables = read_vars(ANSIBLE / "group_vars" / env / "vars.yml")
        vault = read_vars(ANSIBLE / "group_vars" / env / "vault.yml")
        if env == scenario.env:
            for key in B2_PAIR:
                vault.pop(key, None)
            if scenario.b2_pair:
                vault.update(dict.fromkeys(B2_PAIR, PLACEHOLDER))
            vault.pop(HEALTHCHECKS_KEY, None)
            if scenario.ping_key:
                vault[HEALTHCHECKS_KEY] = PLACEHOLDER
        write_vars(variables, target / "group_vars" / env / "vars.yml")
        write_vars(vault, target / "group_vars" / env / "vault.yml")


def run_scenario(scenario: Scenario, expressions: Expressions, variables: list[str]) -> str | None:
    """None when the scenario holds, else the tail of Ansible's own report."""
    host = environments(ANSIBLE)[scenario.env][0]
    with tempfile.TemporaryDirectory() as scratch:
        inventory_dir = Path(scratch) / "inventory"
        playbooks = Path(scratch) / "playbooks"
        inventory_dir.mkdir()
        playbooks.mkdir()
        # deploy.yml reads its build inputs under playbook_dir.
        (playbooks / "files").symlink_to(ANSIBLE / "files")
        write_inventory(inventory_dir, scenario)
        (inventory_dir / "ansible.cfg").write_text(
            "[defaults]\ninventory = ./hosts.yml\nretry_files_enabled = False\nnocolor = 1\n",
            encoding="utf-8",
        )
        write_vars(
            scenario_play(scenario, host, expressions, variables, image_id()),
            playbooks / "scenario.yml",
        )
        env = dict(os.environ, ANSIBLE_CONFIG=str(inventory_dir / "ansible.cfg"), PYTHONDONTWRITEBYTECODE="1")
        env.pop("ANSIBLE_VAULT_IDENTITY_LIST", None)
        result = subprocess.run(
            ["ansible-playbook", "scenario.yml"],
            cwd=playbooks, env=env, capture_output=True, text=True,
        )
    if result.returncode == 0:
        return None
    report = (result.stdout + result.stderr).splitlines()
    return "\n".join(line for line in report if "DEPRECATION" not in line and "Origin:" not in line)[-1800:]


def variables() -> int:
    """Every scenario's generated playbook passes on the committed inventory."""
    require("ansible-static", "ansible-playbook")
    expressions = harvest(DEPLOY)
    shared = list(read_vars(ANSIBLE / "group_vars" / "all.yml"))

    def declared(scenario: Scenario) -> list[str]:
        # A scenario without the ping URL has none to evaluate.
        shared_names = [name for name in shared if scenario.ping_url or name != HEALTHCHECKS_URL]
        return shared_names + list(read_vars(ANSIBLE / "group_vars" / scenario.env / "vars.yml"))

    with ThreadPoolExecutor(max_workers=4) as pool:
        reports = list(pool.map(lambda scenario: run_scenario(scenario, expressions, declared(scenario)), SCENARIOS))
    failures = [f"{scenario.name}:\n{report}" for scenario, report in zip(SCENARIOS, reports) if report]
    for failure in failures:
        print(f"  scenario {failure}", file=sys.stderr)
    if failures:
        print(f"[ansible-static] vars: {len(failures)} of {len(SCENARIOS)} scenario(s) failed", file=sys.stderr)
        return 1
    print(f"[ansible-static] vars: {len(SCENARIOS)} scenarios hold")
    return 0


def main() -> int:
    steps = {"lint": lint, "vars": variables, "inventory": inventory}
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("step", nargs="+", choices=tuple(steps), help="checks to run")
    args = parser.parse_args()
    return max(steps[step]() for step in args.step)


if __name__ == "__main__":
    sys.exit(main())
