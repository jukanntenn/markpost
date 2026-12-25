# RFC: Telemetry-gap rules key on a metric the backend emits

Status: implemented

English | [中文](2026-12-25-telemetry-gap-rules-key-on-an-emitted-metric.zh.md)

## Problem

All three `Telemetry gap` rules fired at every evaluation, and only production's stood for a real gap. Each queried `absent_over_time(process.runtime.go.goroutines{…}[10m])` — an instrument the backend does not register. The runtime instruments are the contrib `go.*` family ([the metrics wiring change](../architecture/2026-10-11-metrics-wiring-runtime-source.md)); the hand-rolled `process.runtime.go.*` gauges are what that change removed, and the store held no series under their name for any environment. The [tenant set's rebuild](../process/2026-12-06-grafana-tenant-contract.md) of 2026-12-13 keyed the gap rules and the dashboards on the removed name.

`absent_over_time` on a name nothing sends is true at every evaluation. dev and staging, both shipping telemetry, paged as critical on every repeat of the notification policy, and a real gap read exactly like the two false ones beside it. The four dashboards keyed their `$env` variable on the same name, so the variable held no environment, and the runtime dashboard's goroutine panel drew nothing.

No gate could see it. The structural check proves that Grafana loads a file; a query on a metric nothing emits loads and evaluates cleanly. The inventory in [`docs/metrics.md`](../../../../docs/metrics.md) is generated from the backend's instrument declarations and already listed the truth — nothing compared a query against it.

## Decision

**A Grafana query may only name a metric the backend emits.** [`scripts/check_grafana_files.py`](../../../../scripts/check_grafana_files.py) reads every query in the provisioning tree — a target's `expr`, a template variable's `definition` and `query` — and holds each dotted name against `docs/metrics.md`, the inventory [`backend/tools/metricsdoc`](../../../../backend/tools/metricsdoc/main.go) generates. A histogram is listed once by its instrument; its `_bucket`, `_count` and `_sum` series pass. A name outside the inventory is a finding before any push. So is a missing inventory: the check reads the file beside the script when the repository's is not where it runs, and fails when neither is there rather than pass for want of its reference — [grafana-tenant.yml](../../../../devops/ansible/grafana-tenant.yml) copies it into the smoke's scratch directory on hs1.

**The two telemetry-gap rules key on `go.goroutine.count`.** It is the runtime gauge every environment's process emits on its own schedule, whatever the traffic.

**dev has no telemetry-gap rule.** dev owes no uptime — [`group_vars/dev/vars.yml`](../../../../devops/ansible/group_vars/dev/vars.yml) says crashing it is acceptable — so a silent dev box is not a fault anyone is paged for. Its telemetry still reaches the dashboards. The rule leaves the instance through `deleteRules` in [`markpost-rules.yaml`](../../../../devops/ansible/files/grafana/provisioning/alerting/markpost-rules.yaml).

**Staging's gap rule warns; production's is critical.** The platform routes an alert by its `severity` label alone, so staging rehearses the rule and its delivery path at warning severity, and only production pages as critical. This supersedes the tenant contract's inventory in part: its per-environment gap rules covered dev at critical severity for all three.

The business rules are untouched. Seven days of dev and staging telemetry show none within reach of its threshold: no 5xx series at all, a p95 at most 0.3 s, and a request rate never below 26% of its hour-ago baseline — the monitor probes are a steady floor under both environments.

## Verification

- `python3 scripts/check_grafana_files.py --tree devops/ansible/files/grafana/provisioning` passes on this tree (4 dashboards, 11 rules in 4 groups). The same checker on the tree before this change reports 12 findings, every one naming the removed metric and none naming anything else.
- `python3 scripts/check_grafana_files_test.py`: 8 tests pass. Two plant the removed name in a rule and in a dashboard variable; one proves a missing inventory fails the check.
- `ansible-playbook devops/ansible/grafana-tenant.yml --tags check`: the smoke on hs1 loads the tree on `docker.io/grafana/grafana:13.4.0`.
- After the push the reloader logs `200 Alerting config reloaded` (2026-12-25T15:38:54Z) and `/api/prometheus/grafana/api/v1/rules` holds eleven markpost rules: `Telemetry gap (staging)` inactive at warning severity, `Telemetry gap (production)` firing at critical, no dev rule.

## Alternatives considered

**Keep dev's rule and pause it**, as the error-log rule is paused. A paused rule is still provisioned and still read as inventory; a rule nobody wants an alert from is removed.

**Split every rule per environment so each can carry its own severity.** It doubles the rule count to answer a problem the history does not show. Only the gap rules are per environment, because a silent environment is the one fault only that environment can report; the business rules aggregate staging and production and page on either.

**Deny the removed `process.runtime.go.*` names.** It guards the one rename already made. Holding queries to the inventory guards every rename the backend makes after, in the rules and in the dashboards alike.

**Reinstate the hand-rolled instruments so the backend matches the rules.** The wiring change deleted them so that one instrumentation serves both pipelines. Making the backend match a wrong query inverts the ownership: the inventory follows the backend's declarations, and the queries follow the inventory.

## Consequences

markpost's false criticals are gone: after the push the folder holds one active alert, production's real gap, where it held three. The dashboards' environment variable is populated again, and the goroutine panel draws.

What it costs and leaves open:

- **The check is about names, not presence.** A declared instrument nothing has recorded yet — a failure counter before its first failure — passes and selects no series until the first event. That is what a rate rule wants; a rule that must fire on absence keys on an instrument that flows, which is why the gap rules use the runtime gauge.
- **Production's gap is real until production is deployed.** Its collector endpoint is the retired public ingress; the LAN endpoint waits in `group_vars/production/vars.yml` for the deploy that carries it.
- **How loud an alert is stays the platform's.** The repeat interval and the absence of resolved notifications belong to the root notification policy, which every project shares; this repository sets severity and nothing more.
