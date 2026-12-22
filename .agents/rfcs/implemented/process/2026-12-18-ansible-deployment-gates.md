# RFC: Ansible deployment gates in the lint group and on a synthetic inventory

Status: implemented

English | [中文](2026-12-18-ansible-deployment-gates.zh.md)

## Problem

The deployment under `devops/ansible/` had gates — syntax, template renders, compose shape, the Caddyfile family — but they were wired so that the places deployment errors actually appeared were not the places they looked.

**The agent loop never ran them.** The root `prek.toml` put no devops hook in the `lint` group, so the Stop hook's `prek run --group lint --all-files` selected only the Go, TypeScript and JavaScript linters. The deployment gates ran at commit time and in CI, after the work was written.

**Nothing checked style or idiom.** There was no yamllint and no ansible-lint; the tree's style was whatever the last editor left. Measured on the tree before the change: yamllint reported two long lines, and ansible-lint seven findings in four rules — those two lines, two `command-instead-of-module`, one `no-changed-when` and two `run-once`; all but one in `deploy.yml`.

**Nothing evaluated what the playbook computed between tasks.** `ansible-playbook --syntax-check` parsed, and the template gate rendered templates; neither saw a `set_fact`, a `when:` condition or an `assert`. The [scheduled-jobs change](../architecture/2026-12-16-scheduled-jobs-ownership.md) wrote an image-id expression that was not valid Jinja, and its pull request found that by extracting the task into a scratch playbook and evaluating it by hand. The conditions that decided whether a tier ran were first evaluated on a deploy that had already reached a host, and the template gate's fixtures were hand-copied from `group_vars`, so a condition and its fixture could disagree with nothing to notice.

**The missing-tool contract had two exceptions.** The [drift-gates record](2026-12-13-caddyfile-core-and-config-drift-gates.md) holds that a missing tool skips a local run with a notice and fails CI. The `ansible-syntax` hook skipped with no CI branch at all when neither `ansible-playbook` nor `uvx` existed, and `grafana-files-tests` skipped without PyYAML the same way.

**An unregistered template passed.** `scripts/check-ansible-templates.py` rendered every template and parsed only those listed in its `CHECKS`; a template nobody registered was rendered and dropped.

## Decision

Five changes in the root `prek.toml` and its scripts. No playbook, template or host behavior changes; the deployment files change only to clear the lint baseline.

**1. Read-only devops gates are in the `lint` group.** `ansible-templates`, `compose-shape`, `compose-config`, `caddy-validate`, `caddy-purity` and `caddy-equivalence` declare `groups = ["lint"]`, as do the new hooks below. The unit-suite hooks (`caddyfiles-tests`, `compose-shape-tests`, `grafana-files-tests`, `backup-script-tests`) stay ungrouped: a suite gates a push, not a turn.

**2. yamllint and ansible-lint run over `devops/ansible`.** The configurations live at the repository root beside `ansible.cfg`, as `.yamllint.yml` and `.ansible-lint.yml`. prettier stays the formatter of record: each rule it already decides is set to agree with its output, and yamllint carries the rest — the long line, the octal value left unquoted. ansible-lint reads the same file, so both tools run one rule set; comment indentation stays with prettier and octal values must be quoted, the two settings it requires of a custom file before it stops warning on every run. The hook `ansible-lint` runs it through `scripts/check_ansible.py lint`, offline, over every playbook; that includes `ansible-playbook --syntax-check`, and the separate syntax hook is retired.

**3. A static check runs on a synthetic inventory.** The hook `ansible-static` runs `scripts/check_ansible.py vars inventory`. `vars` builds a throwaway copy of the inventory — `hosts.yml`, `group_vars` and `host_vars` as committed, with every `!vault` value replaced by a placeholder — and runs one generated playbook per scenario through `ansible-playbook` against `connection: local`. Each generated playbook asserts that:

- every variable declared in `group_vars/all.yml` and in the scenario environment's `vars.yml` evaluates, so a reference to an undefined name fails;
- every `when:` condition, `assert` condition and `set_fact` value in `deploy.yml` evaluates;
- each switch has the value its scenario demands;
- `archival_image_id` equals the sha256 of its two build inputs.

`inventory` checks, without Ansible, that every inventory host has a `host_vars` file defining `user` and `home`, that no `host_vars` file is orphaned, and that each environment's `vars.yml` names its own `env`.

| Scenario | `archival_enabled` | Healthchecks condition |
| --- | --- | --- |
| dev, with or without the B2 pair | false | — |
| staging or production without the B2 pair | false | — |
| staging or production with the B2 pair | true | — |
| ping key vaulted and `healthchecks_ping_url` set | — | true |
| ping key vaulted and the URL missing | — | false |

The Healthchecks condition is the playbook's own assert that refuses a deploy when the vaulted key has no base URL; the static check evaluates that expression, it does not restate it.

**4. Tool environments are managed, so nothing skips silently.** `yamllint`, `ansible-lint` and `ansible-static` are `language = "python"` hooks with pinned `additional_dependencies`: prek builds the environment, the tool cannot be absent, and no skip branch is written. `grafana-files-tests` runs from a managed PyYAML for the same reason, and its skip branch is gone. This narrows, without reversing, the [prek record's](2026-08-12-prek-single-source-of-format-and-lint.md) graceful-skip rule: a hook that depends on a tool present on the machine keeps that dependency; a hook whose tool prek can install no longer depends on the machine.

**5. A template is registered or exempted.** A template under `devops/ansible/templates/` must appear in `CHECKS` or in an `EXEMPT` mapping that names the gate which validates it; anything else fails the template gate.

### What the static check does not do

It evaluates expressions, not their meaning: a condition that is wrong but evaluable passes. Only `deploy.yml` is harvested; the two hs1 playbooks compare registered results and state this check does not model. A registered result is seeded with the shape a module result has, so an expression may evaluate against values no deploy produces. The template gate keeps its hand-copied fixtures.

## Alternatives considered

**Leave the gates ungrouped and accept commit-time feedback.** Zero work, but the Stop hook is where an agent session reads its verdict; a gate that runs only when a commit is attempted is read as a failure of the commit rather than of the edit.

**One aggregator script, as the ops repository's `scripts/lint.sh` does.** One entry point and one failure list, but it duplicates what prek already is: the [prek record](2026-08-12-prek-single-source-of-format-and-lint.md) holds that every check is declared exactly once in prek. The ops repository has no hooks at all and enforces its script by convention; here each check stays a hook with its own file trigger and its own verdict line.

**A `devops/prek.toml` project for the devops hooks.** Symmetry with the four code trees, but most of these gates are cross-tree contracts — the Caddyfile wrappers against `docker/caddy/core`, the compose family against the production render — and must stay at the root. A split that leaves half the devops hooks at the root buys a shorter root file at the price of two places to look. Deferred.

**molecule, or `ansible-playbook --check` against a real host.** Exercises the real modules, but needs an SSH path and the vault identities; neither exists in CI, and the errors this record is about are controller-side expressions that need no host.

**Read the template gate's fixtures from the synthetic inventory.** Removes the hand copy and its drift, the way the ops repository's `render-check.py` reads real `defaults` and `host_vars`. It touches three gate scripts and the compose-shape and Caddyfile checks that share the fixture loader, and stands on its own; it is recorded as a follow-up rather than folded in.

**ruff, shfmt and shellcheck for the shipped scripts.** Before the scheduled-jobs change the tree shipped six Python scripts and a shell script; after it the one shipped Python file, `backup.py`, has a thirteen-case unit suite and is compiled in the image build. A linter over one clean file is a dependency without a finding; it can be added when a second script gives it work.

**Exempting lint findings by widening the skip list.** Of the seven baseline findings, the two long lines fold and the two `command` calls take a `noqa` each; the skip list holds `run-once` alone, whose concern, the `free` strategy, the playbook does not use, and the profile stays ansible-lint's default.

## Consequences

The Stop hook ends every agent turn with the deployment gates, so an edit under `devops/ansible/` reads its verdict where the session reads the rest of its lint. The cost is time: ansible-lint and one generated playbook per scenario run on every turn — the eight run in parallel and take about two seconds on the development machine — and a machine's first run also builds the tool environments. The unit suites stay out of the group for this reason.

The CI lint job builds five more environments. The Ansible meta-package is large; its download is the cost of every lint run until a cache is added.

`ansible-lint`, the `ansible` meta-package and `yamllint` are pinned, so a finding appears because the tree changed, not because the linter did. A bump is a deliberate commit that also clears what the new version finds.

The truth table is written by hand. It states intent — dev never runs the archival tier even with the keys vaulted — and a wrong expectation is a wrong test. It is short, and each row names the one condition it pins.

The synthetic inventory serves the static check alone; the template gate keeps its hand-copied fixtures, and reading them from that inventory is the follow-up recorded under Alternatives considered.

## Verification

- Injected defects fail through the hook `ansible-static`: an undefined reference in `group_vars/all.yml` fails every scenario; a `set_fact` value or `when:` condition that does not evaluate fails each scenario whose expression reaches it; an `archival_image_id` other than the sha256 of its inputs fails every scenario; a switch that turns the tier on for dev fails the dev-with-the-pair scenario alone; a `host_vars` file without a host, a host without `user` and `home`, and an environment whose `vars.yml` names another env each fail `inventory`.
- A template with neither a `CHECKS` entry nor an `EXEMPT` reason fails `ansible-templates`.
- `prek run --group lint --all-files` lists the read-only devops gates; `yamllint` and `ansible-lint` pass on `devops/ansible`, and ansible-lint reports the yamllint configuration as compatible.
- `scripts/check_ansible_test.py`, on its own hook, pins the pure parts: the vault placeholder, the harvest, the inventory findings, the generated play's task order and assertions, the image id and the written inventory.
