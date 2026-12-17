# RFC: One deploy playbook, one switch per optional tier

Status: implemented

English | [中文](2026-12-18-deploy-playbook-one-file-one-switch.zh.md)

## Problem

`devops/ansible/deploy.yml` is the only entry point that reaches the application hosts, and it read as a log of what was added when. The condition that switches the archival tier on — staging or production, and the B2 key pair vaulted — was spelled out eleven times: five in the playbook, six in the compose template it renders. Changing what "the tier is on" means was an eleven-place edit, and nothing listed the places. Comments carried each task's history — which rehearsal found what, which version a flag was checked against — so the file grew with every incident, while the contracts a reader needed, what must validate before what and which task must precede which, sat inside the same paragraphs.

With the scheduled jobs inside the images ([record](../architecture/2026-12-16-scheduled-jobs-ownership.md)) the playbook no longer provisions the host: no package, cron entry or supervisor program. What remained was a release path — stage the files, reload the gateway, start postgres, migrate, start the app, verify — with two optional pieces hanging off it, the production host gateway and the archival tier. How to arrange that was open: task files per concern, roles, or one file.

## Decision

**One file.** Every task of the deployment stays in `deploy.yml`: there is no `roles/` and no `tasks/` directory. The release path reads top to bottom in one place, and the gates and documents that name paths under `devops/ansible/` keep them.

**One switch per optional tier.** `group_vars/all.yml` defines the switch. `archival_enabled` is `env in ['staging', 'production'] and b2_repo_key_id is defined`, the condition the playbook and the compose template spelled out eleven times, written once. The playbook's `when:` lines, the pull task's service list and the compose template's `{% if %}` blocks read `archival_enabled`. The derivation does not change: the setup order of the [WAL-archival record](../architecture/2026-07-09-wal-archival-disaster-recovery.md) — create the bucket and the no-delete key, vault the pair, deploy — holds as before, and removing the vault variables does not uninstall the tier. The production host gateway keeps `env == 'production'`: that is one condition on three adjacent tasks, not a tier with a contract of its own.

**Comments state contracts, not history.** A comment earns its lines by saying what its task cannot: an ordering the sequence depends on (the pull precedes the Caddyfile whose validation runs the pulled image's caddy; the gateway reload precedes the container flip; postgres, then the migration, then the app), what a failed validation leaves untouched, why the migration task reports changed on every run. The history of a decision — the rehearsal that found it, the record that holds it — lives in that record, linked once from the section it explains.

## Alternatives considered

**Task files per concern, imported with tags.** One file per concern with its condition on the `import_tasks` line, and `--skip-tags` over the concerns. The maintainer chose to keep every task in the one playbook: the deployment is twenty-five tasks, the release path is read in one place, and the split would have added a directory, a handlers file and a tag vocabulary for pieces of three to five tasks each.

**Roles, as the ops repository lays out its services.** Roles answer reuse across many services on many hosts; this repository deploys one service to one host per environment. A role would move `templates/` and `files/` under `roles/`, and with them the path-keyed gates, the gate scripts and every document that names those paths, and return no reuse.

**A playbook per optional tier.** The release would no longer carry the archival tasks, at the price of a second command to remember on every change to the tier and a host that can be deployed without it. The token sync was folded out of `deploy.yml` for a machine boundary, not for size; there is no boundary here.

**Blocks with tags inside the one file.** Named blocks would give each concern one line of output and one tag. They add a nesting level and a `tasks:` indirection to every task, and with the switch written once, what a block would hold is three or four tasks that already share a one-word condition.

**An explicit `archival_enabled: true` per environment.** The switch would be a decision written in each environment's `vars.yml` instead of a fact derived from the vault. That changes the setup order three documents describe, and a flag set before its keys are vaulted trades a green deploy that skips the tier for a template error. The derivation stays; where it is written is what changes.

## Consequences

The tier's condition has one home. Turning the archival tier on or off for an environment, or changing what "on" derives from, is an edit to one line in `group_vars/all.yml`; the playbook, the pull task and the compose template follow, and [the static check](../process/2026-12-18-ansible-deployment-gates.md) evaluates the derivation against its truth table on every turn.

The template gate's fixture carries a second copy of the derivation. `scripts/check-ansible-templates.py` renders with plain values, so its base fixture sets `archival_enabled` and its three archival scenarios override it. The static check evaluates the real derivation against its truth table, which is what keeps the copy honest.

Comments no longer grow with each incident, and a trim can drop a constraint. This one kept every ordering and validation statement and removed narration only; the checks under Verification hold the behavior.

## Verification

- `deploy.yml`'s diff holds task order, every template task's `validate`, the `-e target=` contract and `--check --diff` behavior unchanged: it replaces the eleven conditions with the switch, folds the Caddyfile validation line, marks the two `command` calls for ansible-lint and trims comments.
- The template gate's scenarios render as before, and `ansible-static` passes on the committed inventory.
- `yamllint` and `ansible-lint` pass on the rewritten file.
