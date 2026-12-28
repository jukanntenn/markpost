# RFC: markpost's Grafana tenant contract on the live platform

Status: implemented

English | [中文](2026-12-06-grafana-tenant-contract.zh.md)

Partially superseded by [one Grafana dashboard for markpost](2026-12-28-one-grafana-dashboard.md) — its dashboards decision. The rest of this contract stays, and the two records are cross-linked.

## Problem

Grafana on hs1 — rebuilt by the devops repository when the platform left the NAS, with an empty store and re-issued API keys — is one instance shared by every tenant, and the files under its provisioning directory are the tenants' only interface to it. Grafana reads that directory in name order and stops at the first invalid file; at startup a provisioning error exits the process, so one tenant's mistake takes alerting away from every tenant (`pkg/services/provisioning/provisioning.go:147-150`). No step in this repository ran its files against Grafana before calling them done. A 2026-10-11 rebuild of the tenant set was recorded as implemented but never reached hs1: the instance still evaluates a hand-written set from 2026-10-04 that no repository tracks.

Started in a local Grafana 13.2.1 beside the platform's current files, that rebuilt set stops the process from starting: five of its queries carry `relativeTimeRange: {from: 0, to: 0}`, which Grafana rejects (`pkg/services/ngalert/models/alert_query.go:69-72`). Three more of its traits surface only later: its contact point reuses receiver uid `markpost-email`, which the platform's shared contact-point file already defines, so a start on an empty store exits on the second create (`pkg/services/provisioning/alerting/contact_point_provisioner.go:32-68`); its `policies` entry is replaced by the platform's `policies.yaml`, which sorts later and overwrites the whole policy tree (`pkg/services/provisioning/alerting/notification_policy_provisioner.go:30-42`); and its datasource uids `victoriametrics` and `victorialogs` name no datasource on the instance, whose datasources are `victoria-metrics`, `victoria-logs`, and `jaeger` — provisioning stores the uids unchecked, and at evaluation each such rule fails with `data source not found`.

The set on the instance fails differently: every rule selects by `deployment.environment.name` alone, although every tenant carries that label, so another tenant's traffic raises markpost's alerts.

## Decision

### Ownership boundary

This repository owns markpost's alert rules and its dashboards, and nothing else on the instance. The devops repository owns the instance and what it shares out: compose, datasources, SMTP, and alert delivery — one contact point and one notification policy serving every project on it. A markpost file therefore never carries `contactPoints`, `policies`, `resetPolicies`, or a rule-level `notification_settings`; where an alert goes is not this repository's to say, and the structural check rejects a file that tries. What keeps markpost's alerts apart on the shared routing is the folder: every rule lives in the `markpost` folder, Grafana labels its alerts with that folder (`grafana_folder`), and the platform's policy tells the projects apart by it. The instance's own objects — folders, datasources, the policy tree — are the devops repository's to name.

The tenant files live under `devops/ansible/files/grafana/provisioning/` at the same relative paths they take under the platform's provisioning root: `alerting/markpost-rules.yaml`, `dashboards/markpost.yml`, and `dashboards/markpost/`. Dashboard and rule uids stay in the `markpost-*` namespace, at most 40 characters, and are never reused after a deletion.

### The rules

Twelve rules in four groups (`http`, `delivery`, `telemetry`, `logs`), each group evaluating every minute, reconciling the inventory table in [the runbook](../../../../docs/monitoring.md):

| Rule                                              | Condition                                                                        | For | Severity |
| ------------------------------------------------- | -------------------------------------------------------------------------------- | --- | -------- |
| `markpost-http-5xx-warn`                          | 5xx share of request rate above 5% over 5m                                       | 5m  | warning  |
| `markpost-http-5xx-crit`                          | 5xx share of request rate above 20% over 2m                                      | 2m  | critical |
| `markpost-http-p95`                               | p95 request duration above 1s                                                    | 10m | warning  |
| `markpost-http-rate-collapse`                     | 10m request rate below 20% of its value one hour earlier                         | 10m | critical |
| `markpost-delivery-backlog`                       | `markpost.delivery.pending` above 100                                            | 10m | warning  |
| `markpost-delivery-backlog-growth`                | backlog grew by 50 within 15m                                                    | 0m  | warning  |
| `markpost-delivery-failures`                      | `markpost.delivery.failed_total` rate above zero, one alert per `error_category` | 15m | warning  |
| `markpost-cdn-purge-failures`                     | `markpost.cdn.purge_failure_total` rate above zero (staging, production)         | 15m | warning  |
| `markpost-telemetry-gap-{dev,staging,production}` | no `go.goroutine.count` sample for 10m                                           | 0m  | critical |
| `markpost-error-log-rate`                         | ERROR records above 10 per 5m, per service                                       | 5m  | warning  |

The rules cover dev, staging and production alike: the same rules at the same severity, none an environment's rehearsal. Every query pins `service.name` — the label that separates markpost from the other tenants — and only the telemetry-gap rules slice by environment, one per environment, because a silent environment is the one fault only that environment can report. A rule leaves an environment out only where that environment lacks the signal: the CDN purge-failures rule selects staging and production, since dev has no Cloudflare. The runbook's single failures row is provisioned as two rules, so a delivery failure and a CDN purge failure page with independent thresholds, and the telemetry-gap rules carry an `env` label because Alertmanager-format label names cannot carry the dotted `deployment.environment.name`. `noDataState` is OK on every rule: absent series means "no traffic" — or the pipeline itself down, which is what the telemetry-gap rules fire on while every other rule stays quiet; availability itself is kuma's job. The telemetry-gap rules key on the runtime gauge the backend emits ([the gap-rule decision](../bug-fix/2026-12-25-telemetry-gap-rules-key-on-an-emitted-metric.md)), and the ERROR-log-rate rule reads the log store as a `stats` query and evaluates ([the logs-query decision](../bug-fix/2026-12-26-logs-queries-carry-a-query-type-the-datasource-reads.md)).

### The canonical file form

A rule names one datasource query (`refId` A) and one threshold node (`refId` B), and `condition: B` — the ERROR-log-rate rule a reduce node between the two (`A`, `B`, `C`; `condition: C`), because a stats frame is a series and a threshold reads a value. Grafana fills in what it fills in — `orgId`, `intervalMs`, `maxDataPoints`, the models' internals — and two constraints are not defaults. Every query is instant: Grafana evaluates it at one point whatever its `relativeTimeRange` says, yet refuses the whole file unless each range has `from` greater than `to` (`pkg/services/ngalert/models/alert_query.go:69-72`), so each `from` mirrors the query's own lookback window and nothing more. A summary cannot do arithmetic: a Go template has no operators, and Grafana logs "Error in expanding template" at every evaluation while the annotation comes out empty — a percentage is therefore computed in the query, and its threshold is a percentage too.

Two states are spelled out because their defaults differ: `noDataState` is OK on every rule, where the default alerts whenever traffic stops; `execErrState` is Alerting, the default, spelled out so no reader has to look it up. Each rule names its dashboard (`dashboardUid` and `panelId`, plus a `runbook` annotation). The telemetry-gap rules key on `go.goroutine.count`, the runtime gauge the backend emits: `absent_over_time` on a name nothing sends never stops firing. A query against the logs datasource names one of the types its plugin reads — `instant`, `stats`, `statsRange`, `hits` — since under any other it is answered with log lines. The datasource uids are the platform's three: `victoria-metrics`, `victoria-logs` (plugin `victoriametrics-logs-datasource`), and `jaeger`.

Rules leave the instance through `deleteRules`: provisioning adds and updates by uid and removes none, so a rule taken out of the file keeps running until its uid is listed there. No rule is listed: the file and the instance hold the same twelve.

### Dashboards

The dashboard — one since [the one-dashboard record](2026-12-28-one-grafana-dashboard.md), which owns its layout — keeps the uid it already had, in the `markpost-*` namespace; every query reads the platform's datasource uids, pins `service.name` and filters on the `env` variable. The pin is load-bearing: the store is shared, and `progress` ships `deployment.environment.name` values of its own, so a selector on that label alone drew progress's request rate as markpost's — the only series under `production` in the request-rate panel were progress's. The static check holds every dashboard query to the pin, the `env` variable's own included. The provider sets `folder: markpost` and `updateIntervalSeconds: 30`: at 10 or lower Grafana watches the filesystem instead of polling, and watch events need not cross a Docker bind mount. `allowUiUpdates` is false — the files are the source of truth — and no `folderUid` is set: a rebuilt instance assigns the folder its uid.

### Push and proof

[`grafana-tenant.yml`](../../../../devops/ansible/grafana-tenant.yml) is its own playbook because the observability platform is a different machine than the deploy targets, and `deploy.yml` stays scoped to the app hosts. It holds no Grafana login: no token, no vault identity, no API call. Before the first byte reaches hs1 it proves the files twice. First, [`scripts/check_grafana_files.py`](../../../../scripts/check_grafana_files.py) checks the tree statically where the repository is checked out — it runs under `--check` too. Then, on hs1, the playbook reads the image the platform's Grafana container runs and refuses to go on without it, then starts a throwaway Grafana from that image on a scratch copy of the tree — a random loopback port, a throwaway login, the platform's own instance untouched, the container removed either way. It must load exactly what the repository declares. Only then does the play copy the files: an explicit list that names no file outside this project's own, one `mkdir` of `dashboards/markpost` — the one directory the play makes — world-readable modes, and no `become`: the tree on hs1 belongs to the login user. Unchanged files are no-op copies, so repeated runs leave no residue.

How a pushed file takes effect is the platform's to apply: dashboards appear within the provider's 30-second rescan; alert rules once the platform has reloaded its provisioning, about as long again. The play neither forces nor verifies either, and the platform's own log names what it refused. A file leaves the tree in the same change that removes its copy from the play; a rule leaves by uid under `deleteRules`.

### The structural check

[`scripts/check_grafana_files.py`](../../../../scripts/check_grafana_files.py) runs in two modes. The static check — the default, needing PyYAML and no Grafana — holds the tree to only this project's files; to keys Grafana 13.2.1's schemas actually read, since the provisioning decoder drops an unknown key without a word; to the provider's constraints (folder and name, no `folderUid`, polling above the watch threshold, UI edits refused, the container-side path); to dashboards (uid namespace and length, non-empty titles, `id: null`, every datasource uid resolved against the platform's three); to the queries themselves, rules and dashboards alike — every metric a query names held against the backend's inventory, `service.name` pinned, a logs query of a type its plugin reads; and to rules (no delivery key, the uid namespace, no unescaped `$` where Grafana interpolates, no reserved `grafana_` label prefix, no arithmetic in a summary template, `from` greater than `to` on every datasource query, `condition` naming a query the rule carries, dashboard and panel references resolving into the tree, `deleteRules` staying in the namespace). [`check_grafana_files_test.py`](../../../../scripts/check_grafana_files_test.py) builds a small tree per defect and requires the check to name exactly that defect, and checks the repository's own tree; prek runs it on the checker and the tree, and CI on both. `--smoke --image` is the proof the playbook runs on hs1.

## Verification

The unit suite fails on each defect it plants, one at a time and named exactly, and passes on the committed tree; prek runs it whenever the checker or the tree changes, and CI runs it on both. A Grafana 13.4.0, the platform's image, started on the tree by the smoke loads exactly the four dashboards and the twelve rules into the `markpost` folder and creates no other folder; on a defective tree it fails naming the miss, and the throwaway container is removed either way. `grafana-tenant.yml` passes `ansible-playbook --syntax-check`; `--check` writes nothing and skips the smoke; without the platform's Grafana container in sight it fails before pushing anything; a run asks for no vault password and holds no credential; a second run after a push copies nothing. The runbook and its Chinese counterpart describe the rules-only delivery boundary, the inventory table above, and the environment coverage.

## Alternatives considered

**Rewrite the tenant set to a new shape.** This contract's earlier draft: production-only selectors, minimal-JSON dashboards, a restart-based apply with live assertions, a tenant-owned contact point. It lost: the production-only scope drops the per-environment telemetry-gap alerts, the one alarm a silent environment raises; the tenant-owned contact point competes with the platform's shared contact-point file for the same stored receivers — file provisioning matches a receiver by uid against one read of the store, so with both files present a start on an empty database exits on the second create (measured: `alerting.notifications.contact-points.uidInUse`); and the restart hands this repository the shared instance's availability on every push. The repair keeps the rules and dashboards that exist, fixes what Grafana rejects, and leaves delivery — uniform for every project — with the platform.

**Ship the contact point from this repository.** The delivery half of that earlier draft, recorded on its own because ownership is the part likeliest to be re-litigated. The uid competition above is the mechanism; the deeper reason is that delivery is one configuration for every project, so a tenant copy of it is always a second writer over state the platform owns.

**Rewrite the dashboards as minimal JSON.** Grafana fills unset panel and dashboard fields, and the four exported models carry less change than a rewrite that touches every file and, per uid change, needs two pushes — Grafana 13.2.1 refuses the in-place save at every rescan with `deprecatedInternalID … is already in use` until the old uid is gone.

**Apply alerting files through the reload endpoint or a restart.** `POST /api/admin/provisioning/alerting/reload` answers 403 to a service account — the endpoint needs the Grafana Admin role, one above organization Admin (`pkg/api/accesscontrol.go:58-74`) — and a restart puts this repository in charge of the shared instance's uptime on every push. The play does neither: dashboards rescan themselves, and alerting files apply when the platform next applies its own.

**Manage alerting through the HTTP API.** Scripted pushes re-invent the create, update, and delete ordering the provisioner already owns, need a credential for every change rather than for nothing, and stop being reviewable as file copies.

**Port the dashboards from the NAS instance.** The move to hs1 wiped the old volume, and its dashboards read the `process.runtime.go.*` instruments [the metrics wiring change](../architecture/2026-10-11-metrics-wiring-runtime-source.md) removed; the shipped dashboards are the rewritten ones, with their datasource uids and runtime metric corrected.

**Generate the dashboards.** Grafana's as-code tools carry the same panel model or add a build step: the Terraform provider and the Foundation SDK keep the model, the collection serves Grafana Cloud only, the Operator is Kubernetes-only and does not manage alerting, Grafonnet is officially unsupported, and the dashboard v2 schema nests every panel in `kind` and `spec` wrappers.

**Record the error-log rate in vmalert.** A recording rule of `type: vlogs` turns the ERROR count into a metric an ordinary rule reads; it belongs to the platform, and the rule needs none: it reads the log store as a `stats` query ([the logs-query decision](../bug-fix/2026-12-26-logs-queries-carry-a-query-type-the-datasource-reads.md)).

**Keep dashboard links out of the rules.** The link costs one field pair and one annotation per rule; without it, every notification opens a search for the right dashboard.

**Split the contract into one RFC per decision.** Ownership, file form, proof, and the check form one contract: on a shared instance, each depends on the others to mean anything.

## Consequences

What the contract bought: markpost's rules and dashboards are reviewable files proven against the platform's own image before any byte reaches hs1; the push carries no credential, asks for no vault password, and cannot restart, reload, or call the instance, so a markpost push cannot itself take the instance down; and a rebuilt platform re-onboards markpost by a file copy.

What it costs and leaves open:

- **Shared blast radius at a start.** Any tenant's invalid file still removes alerting from every tenant at the next start, and the smoke does not bound what another tenant ships; it bounds this project's files only.
- **The apply is not ours to force.** Alert rules take effect when the platform next applies its provisioning, and until then the instance keeps evaluating the rules it already holds. The platform's log is the only signal; this repository can neither shorten the lag nor see it from here.
- **The proof needs the platform up.** The smoke runs against the image the platform's container uses, so a Grafana that is down or mid-rebuild on hs1 blocks the push — deliberately, since proving the files against any other image proves nothing.
- **Files and backend land together.** The telemetry-gap rules and the dashboard's Runtime row key on `go.goroutine.count`, and the static check holds every metric a query names against the backend's generated inventory — a query cannot name an instrument the backend does not emit ([the gap-rule decision](../bug-fix/2026-12-25-telemetry-gap-rules-key-on-an-emitted-metric.md)).
- **The dotted instrument names assume the platform's collector forwards OTLP to VictoriaMetrics natively** — a Prometheus-translation hop renames them, and every query goes quiet.
- **Thresholds.** Every threshold is a starting point, and the store holds no history older than the platform's move to hs1.
- **Platform-side gaps.** The root policy's default receiver is `markpost-alerts`, so every alert of the instance's third tenant lands in markpost's channel; the instance sets no root URL, so links in notifications point at localhost; mailrise routes every recipient to one Feishu bot; the instance updates its unpinned preinstalled plugins from grafana.com at every start. All of them belong to the devops repository, which owns delivery.
- **The structural check is not Grafana.** It encodes the defects found so far, and the smoke loads the files into an empty store: a rule that only fails at evaluation — a selector that matches nothing, a datasource the platform has not defined — still reaches the instance. Loading proves the files; only traffic proves the rules.
