# RFC: Ansible deployment gates in the lint group and on a synthetic inventory

Status: proposed

English | [中文](2026-12-18-ansible-deployment-gates.zh.md)

## Problem

The deployment under `devops/ansible/` has gates — syntax, template renders, compose shape, the Caddyfile family — but they are wired so that the places deployment errors actually appear are not the places they look.

**The agent loop never runs them.** The root `prek.toml` puts no devops hook in the `lint` group, so the Stop hook's `prek run --group lint --all-files` selects only the Go, TypeScript and JavaScript linters. The deployment gates run at commit time and in CI, after the work is written.

**Nothing checks style or idiom.** There is no yamllint and no ansible-lint; the tree's style is whatever the last editor left. Measured on the tree before this change: yamllint reports two long lines, and ansible-lint reports seven findings in four rules — those two lines, two `command-instead-of-module`, one `no-changed-when` and two `run-once`; all but one sit in `deploy.yml`.

**Nothing evaluates what the playbook computes between tasks.** `ansible-playbook --syntax-check` parses, and the template gate renders templates; neither sees a `set_fact`, a `when:` condition or an `assert`. The [scheduled-jobs change](../../implemented/architecture/2026-12-16-scheduled-jobs-ownership.md) wrote an image-id expression that was not valid Jinja, and its pull request found that by extracting the task into a scratch playbook and evaluating it by hand. The conditions that decide whether a tier runs are first evaluated on a deploy that has already reached a host, and the template gate's fixtures are hand-copied from `group_vars`, so a condition and its fixture can disagree with nothing to notice.

**The missing-tool contract has two exceptions.** The [drift-gates record](../../implemented/process/2026-12-13-caddyfile-core-and-config-drift-gates.md) holds that a missing tool skips a local run with a notice and fails CI. The `ansible-syntax` hook skips with no CI branch at all when neither `ansible-playbook` nor `uvx` exists, and `grafana-files-tests` skips without PyYAML the same way.

**An unregistered template passes.** `scripts/check-ansible-templates.py` renders every template and parses only those listed in its `CHECKS`; a template nobody registered is rendered and dropped.

## Proposal

Five changes in the root `prek.toml` and its scripts. No playbook, template or host behavior changes; the deployment files change only to clear the lint baseline.

**1. Read-only devops gates join the `lint` group.** `ansible-templates`, `compose-shape`, `compose-config`, `caddy-validate`, `caddy-purity` and `caddy-equivalence` declare `groups = ["lint"]`, as do the new hooks below. The unit-suite hooks (`caddyfiles-tests`, `compose-shape-tests`, `grafana-files-tests`, `backup-script-tests`) stay ungrouped: a suite gates a push, not a turn.

**2. yamllint and ansible-lint over `devops/ansible`.** The configurations live at the repository root beside `ansible.cfg`, as `.yamllint.yml` and `.ansible-lint.yml`. prettier stays the formatter of record: each rule it already decides is set to agree with its output, and yamllint carries the rest — the long line, the octal value left unquoted. ansible-lint reads the same file, so both tools run one rule set; comment indentation stays with prettier and octal values must be quoted, the two settings it requires of a custom file before it stops warning on every run. The hook `ansible-lint` runs it through `scripts/check_ansible.py lint`, offline, over every playbook; that includes `ansible-playbook --syntax-check` and retires the separate syntax hook.

**3. A static check on a synthetic inventory.** The hook `ansible-static` runs `scripts/check_ansible.py vars inventory`. `vars` builds a throwaway copy of the inventory — `hosts.yml`, `group_vars` and `host_vars` as committed, with every `!vault` value replaced by a placeholder — and runs one generated playbook per scenario through `ansible-playbook` against `connection: local`. Each generated playbook asserts that:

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

**4. Managed tool environments, so nothing skips silently.** `yamllint`, `ansible-lint` and `ansible-static` are `language = "python"` hooks with pinned `additional_dependencies`: prek builds the environment, the tool cannot be absent, and no skip branch is written. `grafana-files-tests` runs from a managed PyYAML for the same reason, and its skip branch is gone. This narrows, without reversing, the [prek record's](../../implemented/process/2026-08-12-prek-single-source-of-format-and-lint.md) graceful-skip rule: a hook that depends on a tool present on the machine keeps that dependency; a hook whose tool prek can install no longer depends on the machine.

**5. Register or exempt.** A template under `devops/ansible/templates/` must appear in `CHECKS` or in an `EXEMPT` mapping that names the gate which validates it; anything else fails the template gate.

### What the static check does not do

It evaluates expressions, not their meaning: a condition that is wrong but evaluable passes. Only `deploy.yml` is harvested; the two hs1 playbooks compare registered results and state this check does not model. A registered result is seeded with the shape a module result has, so an expression may evaluate against values no deploy produces. The template gate keeps its hand-copied fixtures; reading them from the synthetic inventory is a follow-up, not part of this change.

## Alternatives considered

**Leave the gates ungrouped and accept commit-time feedback.** Zero work, but the Stop hook is where an agent session reads its verdict; a gate that runs only when a commit is attempted is read as a failure of the commit rather than of the edit.

**One aggregator script, as the ops repository's `scripts/lint.sh` does.** One entry point and one failure list, but it duplicates what prek already is: the [prek record](../../implemented/process/2026-08-12-prek-single-source-of-format-and-lint.md) holds that every check is declared exactly once in prek. The ops repository has no hooks at all and enforces its script by convention; here each check stays a hook with its own file trigger and its own verdict line.

**A `devops/prek.toml` project for the devops hooks.** Symmetry with the four code trees, but most of these gates are cross-tree contracts — the Caddyfile wrappers against `docker/caddy/core`, the compose family against the production render — and must stay at the root. A split that leaves half the devops hooks at the root buys a shorter root file at the price of two places to look. Deferred.

**molecule, or `ansible-playbook --check` against a real host.** Exercises the real modules, but needs an SSH path and the vault identities; neither exists in CI, and the errors this change is about are controller-side expressions that need no host.

**Read the template gate's fixtures from the synthetic inventory now.** Removes the hand copy and its drift, the way the ops repository's `render-check.py` reads real `defaults` and `host_vars`. It touches three gate scripts and the compose-shape and Caddyfile checks that share the fixture loader, and stands on its own; it is recorded as a follow-up rather than folded in.

**ruff, shfmt and shellcheck for the shipped scripts.** Before the scheduled-jobs change the tree shipped six Python scripts and a shell script; after it the one shipped Python file, `backup.py`, has a thirteen-case unit suite and is compiled in the image build. A linter over one clean file is a dependency without a finding; it can be added when a second script gives it work.

**Exempting lint findings by widening the skip list.** Of the seven baseline findings, the two long lines fold and the two `command` calls take a `noqa` each; the skip list holds `run-once` alone, whose concern, the `free` strategy, the playbook does not use, and the profile stays ansible-lint's default.

## Acceptance criteria

- `prek run --group lint --all-files` lists the read-only devops gates.
- `yamllint` and `ansible-lint` pass on `devops/ansible`; the configurations sit at the repository root.
- `ansible-static` passes on the committed inventory, and fails for each of: an undefined reference in `group_vars/all.yml`, a `set_fact` or `when:` expression that does not evaluate, a switch whose value contradicts the table, a `host_vars` file without a host or a host without `user` and `home`.
- `grafana-files-tests` and the new hooks have no skip branch: their tools come from the prek-managed environment, on any machine.
- A new template without a `CHECKS` entry or an `EXEMPT` reason fails `ansible-templates`.
- The unit suite of the static check runs on its own hook.

## Risks

**The Stop hook gets slower.** Every turn now ends with ansible-lint and one generated playbook per scenario — the eight run in parallel and take about two seconds on the development machine; the first run on a machine also builds the tool environments. The unit suites stay out of the group for this reason, and the cost is measured and recorded when the change lands.

**The CI lint job builds five more environments.** The Ansible meta-package is large; its download is the cost of every lint run until a cache is added.

**Pinned versions go stale on purpose.** `ansible-lint`, the `ansible` meta-package and `yamllint` are pinned so a finding appears because the tree changed, not because the linter did; a bump is a deliberate commit that also clears what the new version finds.

**The truth table is written by hand.** It states intent — dev never runs the archival tier even with the keys vaulted — and a wrong expectation is a wrong test. It is short, and each row names the one condition it pins.

**Harvested expressions run outside their tasks.** Seeding registered results keeps `deploy.yml`'s expressions evaluable, and an expression that depends on a result's real value passes here and still needs a deploy.
