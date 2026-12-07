# RFC: markpost's Grafana tenant contract on the live platform

Status: proposed

English | [中文](2026-12-06-grafana-tenant-contract.zh.md)

## Problem

Grafana on hs1 — rebuilt by the devops repository when the platform left the NAS, with an empty store and re-issued API keys — is one instance shared by every tenant, and the files under its provisioning directory are the tenants' only interface to it. Grafana reads that directory in name order and stops at the first invalid file; at startup a provisioning error exits the process, so one tenant's mistake takes alerting away from every tenant (`pkg/services/provisioning/provisioning.go:147-150`). No step in this repository ran its files against Grafana before calling them done. The [2026-10-11 rebuild](../../implemented/process/2026-10-11-grafana-tenant-rebuild.md) is recorded as implemented, but it never reached hs1: the instance still evaluates a hand-written set from 2026-10-04 that no repository tracks.

Started in a local Grafana 13.2.1 beside the platform's current files, the rebuilt set stops the process from starting: five of its queries carry `relativeTimeRange: {from: 0, to: 0}`, which Grafana rejects (`pkg/services/ngalert/models/alert_query.go:69-72`). Two of its traits show only later: its contact point reuses receiver uid `markpost-email`, which the platform's shared contact-point file already defines, and its `policies` entry is overwritten by the platform's `policies.yaml`, which sorts later and replaces the whole policy tree (`pkg/services/provisioning/alerting/notification_policy_provisioner.go:30-42`). Its datasource uids `victoriametrics` and `victorialogs` name no datasource on the instance, whose datasources are `victoria-metrics`, `victoria-logs`, and `jaeger`. Provisioning stores datasource uids unchecked; at evaluation each such rule fails with `data source not found`, shows error health, and evaluates nothing. Its eight application rules select `service.name=~"markpost(-dev|-staging)?"` and no environment, so dev, staging, and production enter one number.

The set on the instance fails differently: every rule selects by `deployment.environment.name` alone, although every tenant carries that label. Another tenant's production traffic raises markpost's production alerts, and staging, where nobody responds, pages on every instability.

## Proposal

### Ownership boundary

This repository owns markpost's alert rules, its contact point, and its dashboards. The devops repository owns the instance: compose, datasources, SMTP, and the notification-policy tree. A tenant file therefore never carries `policies` or `resetPolicies`. The tenant files live under `devops/ansible/files/grafana/provisioning/` at the same relative paths they take under the platform's provisioning root, following the instance's convention: `alerting/rules-markpost.yaml`, `alerting/contact-points-markpost.yaml`, `dashboards/markpost.yml`, and `dashboards/json/markpost/`. Dashboard uids stay in the `markpost-*` namespace and are never reused after a deletion.

The contact point keeps the definition the instance already evaluates: name `markpost-alerts`, the contact point the platform's notification policy routes markpost alerts to, holding receiver uid `markpost-email`, an email integration delivering through the mailrise gateway. Notifications stay on the email path the platform operates. The platform's shared `alerting/contact-points.yaml`, which the devops repository does not render, still carries a second copy of this receiver with identical content. File provisioning matches a receiver by uid against one read of the stored contact points (`pkg/services/provisioning/alerting/contact_point_provisioner.go:32-68`). An entry that read finds is updated, so whichever file is applied later decides the stored form; one it does not find is created, so with both files present a start on an empty database fails on the second create and Grafana exits. The playbook's contact-point assertion fails on any divergence. Removing markpost's entry from the shared file is the platform's follow-up.

### Production-only alerting

Every datasource query in every rule pins `service.name="markpost"` and `deployment.environment.name="production"`. The first label separates markpost from the other tenants; the second keeps dev and staging out of alerting, where nobody responds. Both environments remain visible on the dashboards. Nine rules replace the eleven on the instance, all in group `markpost` with a one-minute interval:

| Rule                          | Condition                                                                   | Pending | Severity |
| ----------------------------- | --------------------------------------------------------------------------- | ------- | -------- |
| `markpost-http-5xx-warn`      | 5xx share of requests above 5% over 5m                                      | 5m      | warning  |
| `markpost-http-5xx-crit`      | 5xx share of requests above 20% over 2m                                     | 2m      | critical |
| `markpost-http-p95`           | p95 request duration above 1s                                               | 10m     | warning  |
| `markpost-http-rate-collapse` | request rate below 20% of its value one hour earlier, both over 10m         | 10m     | critical |
| `markpost-delivery-backlog`   | `markpost.delivery.pending` above 100                                       | 10m     | warning  |
| `markpost-delivery-failures`  | `markpost.delivery.failed_total` increasing, one alert per `error_category` | 15m     | warning  |
| `markpost-cdn-purge-failures` | `markpost.cdn.purge_failure_total` increasing                               | 15m     | warning  |
| `markpost-error-logs`         | at least one ERROR log line from production in 5m                           | none    | warning  |
| `markpost-telemetry-gap`      | no `go.goroutine.count` sample for 10m                                      | none    | critical |

Three rules of the instance have no successor: the backlog-growth rule repeats the signal of the backlog rule, whose threshold is the state a responder acts on, and the two per-environment telemetry-gap rules collapse into the production one.

### The canonical file form

A rule names one datasource query and one threshold node and omits what Grafana fills in: `orgId`, `isPaused`, `for`, `intervalMs`, `maxDataPoints`, and the refIds inside the models (`pkg/services/provisioning/alerting/rules_types.go:132-149`). A threshold node reads only its `expression` and `conditions[0].evaluator` (`pkg/expr/threshold.go:128-184`). Two constraints are not defaults: `relativeTimeRange.from` must exceed `to` on every datasource query, and a rule's dashboard link is the pair of `__dashboardUid__` and `__panelId__` annotations, from which Grafana derives both the rule's dashboard reference and the `DashboardURL` of every notification (`pkg/services/ngalert/models/alert_rule.go:659-673`). Two fields are spelled out because Grafana fills them differently: `noDataState` is OK on every rule, since the default, NoData, alerts whenever traffic stops; `execErrState` is Error on every rule, since the default, Alerting, reports a failed evaluation as the rule firing, where Error reports it as `DatasourceError`. The two 5xx rules also set `keepFiringFor` to 5m.

Rules leave the instance through `deleteRules`. Provisioning never removes a rule that has left a file, and within one file deletions run after the upserts, so a uid appears in `deleteRules` only when the same file no longer defines it. The seven uids of the instance's set that have no successor are listed there.

### Dashboards

Four dashboards in minimal JSON: Grafana fills unset panel and dashboard fields, and provisioning validates only the title (`pkg/services/provisioning/dashboards/types.go:67-90`). Each carries a constant variable `service` holding the regex of markpost's `service.name` values and a query variable `env` for `deployment.environment.name`, scoped to those services, multi-valued with All set to `.*`. Every query filters on both, so the same panel serves each environment alone or together and never shows another tenant. A logs panel that draws numbers sets `queryType` to `stats` or `statsRange`: the logs datasource's default query returns log lines as strings, which a time-series panel cannot draw. A 5xx ratio divides by the request rate and adds `or (0 * <that rate>)`, so traffic without errors draws 0; the quotient alone has no series there, and no line would read as no data. The provider sets `allowUiUpdates` to false and `updateIntervalSeconds` to 30: at 10 or less Grafana watches the file system instead of polling, and watch events need not cross a Docker bind mount. A dashboard's uid does not change in place: Grafana 13.2.1 refuses that save on every rescan with `deprecatedInternalID … is already in use` and keeps the old dashboard, which the folder assertion names. A uid changes in two pushes — the file leaves, the provider drops the dashboard at its next rescan, and the file returns under the new uid.

### Push and proof

[`grafana-tenant.yml`](../../../../devops/ansible/grafana-tenant.yml) copies each whitelisted file to its path under the platform's provisioning root as the inventory user, without become: the tree on hs1 is owned by that user. Dashboards apply at the provider's next rescan. Alerting provisioning has no file watcher, and its reload endpoint is reserved for Grafana admins, a role a service account cannot hold (`pkg/api/accesscontrol.go:58-74`), so the play restarts the Grafana container, the moment the platform applies its own files too. It restarts only when a push or a prune changed something; `-e grafana_force_restart=true` forces it. A Grafana that exits or restart-loops after that start is given back the files the play changed and started on them; a Grafana that is still starting is left on the pushed files.

The assertions read the instance through a Grafana service-account token with the Admin role, vaulted as `grafana_api_token` under the vault identity `markpost-observability`; without it the play fails before pushing anything, because a green run would leave the old rules evaluating. They fail the run on any miss and name what missed: the folder holds exactly the four dashboard uids; every rule has been evaluated since the run began — after a start the API first answers with the evaluations the database restored — and the folder holds exactly the nine rule uids, none paused or in error health; contact point `markpost-alerts` holds exactly the receiver the repository ships and the notification policy names it, as its root or in a route. A Grafana that did not come back fails the run with its own error lines, which name the file.

### Structural check

`scripts/check_grafana_tenant.py` runs from prek and CI over the tenant files and the playbook. It resolves every datasource uid against the instance's three, rejects a datasource query whose `from` does not exceed its `to`, requires both production selectors in every series selector of a rule and both dashboard variables in every one of a dashboard query, follows every rule's dashboard and panel annotations into the dashboards, and requires `noDataState` OK and `execErrState` Error on every rule. A logs query feeds a rule only with `queryType` `stats` and a panel that draws numbers only with `stats` or `statsRange`. It also holds the tenant to its namespace: every uid and contact-point name starts with `markpost-`, no uid is both deleted and defined, no tenant file carries `policies`, each dashboard provider polls above the ten-second watch threshold and refuses UI edits, and the playbook's whitelist names every file of the tenant tree and nothing else.

### Log alerts

One form of logs query enters an alert rule on this stack: an instant `stats` query (`queryType: stats`), which returns the single number a threshold needs. The logs datasource's default query returns log lines and fails evaluation with `input data must be a wide series but got type long`; a `statsRange` query returns a time series and fails with `looks like time series data, only reduced data can be alerted on`. A failed evaluation shows as error health and, with `execErrState` Error, reaches the contact point as `DatasourceError`. `markpost-error-logs` counts the ERROR lines of production over five minutes; production wrote no ERROR line in the seven days before this decision, so the threshold is one line.

## Alternatives considered

**Repair the 2026-10-11 set in place.** Fixing the receiver uid, the time ranges, the datasource uids, and the policies entry makes it start. It keeps everything else that made it hard to review: exported models with every default spelled out, twelve rules including three per-environment gap rules, and application rules that measure dev, staging, and production as one number.

**Port the dashboards from the NAS instance.** The move to hs1 wiped the old volume, and its dashboards read the `process.runtime.go.*` instruments that [the metrics wiring change](../../implemented/architecture/2026-10-11-metrics-wiring-runtime-source.md) removed, so nothing was left to match; the four dashboards are written against the instruments the backend emits now.

**Silence non-production alerts in the notification policy.** A route that drops alerts whose environment is not production leaves the rules evaluating them: the alert list still fills with staging instances, and the tenant cannot own the policy tree. Pinning production in the selectors produces no instance to route.

**Deliver to Feishu through Grafana's webhook receiver.** Grafana ships no Feishu integration; its webhook receiver with a custom payload was verified locally to post interactive cards, a red one on firing and a green one on recovery. It moves the bot URL from mailrise into Grafana's environment, which the platform owns. Deferred: notifications stay on the email path the platform operates.

**Generate the dashboards.** Grafana's as-code tools (the Terraform provider, the Foundation SDK, the Operator, the Ansible collection) carry the same panel model or add a build step; the collection serves Grafana Cloud only, the Operator is Kubernetes-only and does not manage alerting, and Grafonnet is officially unsupported. The dashboard v2 schema nests every panel in `kind` and `spec` wrappers and declares layout separately. For four dashboards, minimal JSON is the shortest supported form.

**Apply alerting files through the reload endpoint.** `POST /api/admin/provisioning/alerting/reload` reads the alerting files again without a restart, but Grafana grants it to the Grafana admin role alone, and a service account tops out at organization Admin: the endpoint answers 403. The basic-auth credential of a human admin would pass, at the price of a person's credential in the deploy path. The restart needs no privilege a service account cannot hold.

**Manage alerting through the HTTP API.** Scripted pushes re-invent the create, update, and delete ordering the provisioner already owns, need the Admin credential for every change rather than for reading the result, and stop being reviewable as file copies.

**Record the error-log rate in vmalert.** A recording rule of `type: vlogs` turns the ERROR count into a metric that an ordinary rule reads. It belongs to the platform, and the instant `stats` query needs no such hop.

**Keep dashboard links out of the rules.** The link costs one annotation pair per rule; without it every notification opens a search for the right dashboard.

**Split the contract into one RFC per decision.** Ownership, scope, file form, and the push form one contract: on a shared instance each depends on the others to mean anything.

## Acceptance criteria

A local Grafana 13.2.1 with VictoriaMetrics v1.151.0 and VictoriaLogs v1.52.0, started on the platform's current files, loads the pushed set: folder `markpost` holds the four dashboards and the nine rules, and contact point `markpost-alerts` holds receiver `markpost-email` alone. Every panel draws data with `env` set to All, to production, and to production and staging together. Traffic from staging, dev, and another tenant leaves every rule Normal; a lost production heartbeat fires `markpost-telemetry-gap`, an ERROR line from production fires `markpost-error-logs`, a notification reaches the email contact point, and a resolved one follows recovery. A second start changes nothing.

`grafana-tenant.yml` passes `ansible-playbook --syntax-check`. Run against that Grafana, a first run restarts the container and passes, and a second run neither changes anything nor restarts. Without the token it fails before pushing. Its assertion names a rule in error health, a rule not evaluated since the run began, a missing rule, and a paused rule; the folder check names a dashboard that is missing or unexpected. A file Grafana rejects leaves Grafana up on the files it held before and the run failing with the line that names the file.

`scripts/check_grafana_tenant.py` passes on the committed files, reports each defect of the 2026-10-11 set when pointed at it, and fails on each defect its unit suite names. The runbook and its Chinese counterpart describe the nine rules and the ownership above.

## Risks

**Shared blast radius.** Any tenant's invalid file still removes alerting from every tenant at the next start, and the playbook's restart is such a start. When the container exits, the play undoes its own files and Grafana is up again on them within about a minute and a half; another tenant's file is not the play's to undo, and a file that only fails at evaluation keeps the instance up and the run red. The structural check and the local load before a push lower the chance; they do not bound it for other tenants.

**Ordering.** The runtime dashboard and the telemetry-gap rule read the `go.*` instruments of [the metrics wiring change](../../implemented/architecture/2026-10-11-metrics-wiring-runtime-source.md). A backend that still exports `process.runtime.go.*` leaves the dashboard empty and the rule firing permanently. The tenant set deploys with or after that backend, and after the platform drops markpost's receiver from its shared contact-point file: with both files on the host, Grafana cannot start on an empty database.

**Thresholds.** Every threshold is a starting point, and the store holds no history older than the platform's move to hs1. The rate-collapse rule also ignores an hour-ago baseline under 0.005 requests per second, so a collapse from near-zero traffic raises nothing.

**Platform-side gaps.** The root policy's default receiver is `markpost-alerts` and its only route is progress's, so every alert of the instance's third tenant, wakewake, lands in markpost's channel; the instance sets no root URL, so links in notifications point at localhost; mailrise routes every recipient to one Feishu bot; the instance updates its unpinned preinstalled plugins from grafana.com at every start, so each restart that applies tenant files depends on that network path. All of them belong to the devops repository.

**The structural check is not Grafana.** It encodes the defects found so far. Only loading the files into Grafana proves them.
