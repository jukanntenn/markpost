# RFC: One Grafana dashboard for markpost

Status: implemented

English | [中文](2026-12-28-one-grafana-dashboard.zh.md)

Partially supersedes [the Grafana tenant contract](2026-12-06-grafana-tenant-contract.md) — its dashboards decision. The rest of that contract stays, and the two records are cross-linked.

## Problem

markpost's telemetry lived on four Grafana dashboards — overview, HTTP, runtime, delivery — each with its own environment picker and time range. Answering "is the service healthy, and where is the fault" opened the overview and then switched to another dashboard for the detail, re-establishing the same context each time. Six of the overview's eight panels repeated a panel the HTTP or delivery dashboard already drew.

Three panels carried nothing that changes over time: `go.config.gogc` and `go.processor.limit` are constants drawn as flat lines, and `go.memory.limit` is empty on every environment because none sets `GOMEMLIMIT`. The request and response body-size histograms answered no operational question — no alert watched them and the runbook never sent anyone to them.

Two signals an operator needs had no panel. `markpost-cdn-purge-failures` linked to the delivery dashboard with no panel, because nothing drew CDN purges. The runbook's triage step for the ERROR log rate alert said to read the records on the ERROR log rate panel, and that panel drew a rate, not a record. The log panels ignored the environment picker, so no dashboard had one context throughout.

## Decision

### One page

[`markpost-overview.json`](../../../../devops/ansible/files/grafana/provisioning/dashboards/markpost/markpost-overview.json) is the only dashboard, titled `markpost`, and it keeps its uid: uids are never reused after a deletion, and a new uid costs two pushes on Grafana 13. One environment picker and one time range bind every panel. The log panels follow the picker too: `deployment.environment.name` is a resource attribute on every signal ([the wiring overhaul](2026-10-04-observability-wiring-overhaul.md)), so the logs queries filter on it with `${env:regex}`.

### The strip answers first

Seven tiles sit above every row: Alerts, Requests, 5xx ratio, p95, Backlog, ERROR logs, Posts. Requests, 5xx ratio and p95 are the RED signals of the HTTP service; Backlog is the delivery queue's depth; ERROR logs counts the log store; Posts is the business count; Alerts is the verdict. Four tiles color their values at the threshold of the alert rule watching the same signal — 5 % and 20 % of 5xx, 1 s of p95, 100 pending attempts, 10 ERROR records in 5 minutes — so a red value is one a rule pages on. Each tile shows one value per environment and, when a single environment is selected, a sparkline.

Two tile queries differ from the panels below them on purpose. Posts counts `increase(…[$__range])`, the posts created in the selected range, because a five-minute rate reads zero on a service of this traffic. ERROR logs is a `stats` query with an explicit `_time:5m`: VictoriaLogs intersects an explicit `_time` filter with the time range the panel sends, so the tile counts the last five minutes whatever the dashboard's range. A `stats` query returns no row when nothing matches, so a quiet five minutes reads "No data" rather than 0.

### Rows, symptoms before causes

Below the strip is one collapsible row per domain, in the order an investigation takes: HTTP (RED: request rate by route, 5xx ratio by route, duration quantiles, active requests), Delivery (backlog over time, dispatched rate, failed rate by error category, enqueue-to-dispatch quantiles, CDN purges), Runtime (USE: goroutines, allocated versus GC goal, memory by type) and Logs (ERROR log rate, latest ERROR records). HTTP and Delivery are open by default; Runtime and Logs are collapsed and issue no queries until opened. The detail panels draw the alert thresholds as lines — 5 % and 20 % on the 5xx ratio, 1 s on the quantiles, 100 on the backlog. The layout is the classic `gridPos` grid.

Every alert rule links to the panel that shows its signal, and Grafana opens such a link on a panel of a collapsed row: `?viewPanel=<id>` resolves a numeric panel id and renders that panel on its own. `markpost-cdn-purge-failures` has its panel — CDN purges, failures red and successes green — and `markpost-error-log-rate` lands in a Logs row that also holds the newest fifty ERROR records, newest first through an `instant` query, the record the runbook's triage step sends the operator to read.

### The Alerts tile scopes by folder

The tile is an Alert list panel filtered on the instance label `grafana_folder="markpost"` — the label Grafana adds to every alert instance a rule in that folder raises, and the same discriminator the platform's routing policy uses ([the tenant contract](2026-12-06-grafana-tenant-contract.md)). It does not use the panel's own "Alerts linked to this dashboard" option: on Grafana 13.4.0 that option filters the rules by `dashboard_uid` on the server and then re-filters them on the client against the `__dashboardUid__` annotation, which the rule APIs no longer return, so the panel is always empty.

### What left, and how the old dashboards left

Ten panels went: the overview's six repeats, the two constants, the empty memory-limit panel and the body-size panel. `go.config.gogc`, `go.processor.limit`, `go.memory.limit` and the body-size histograms are still emitted; a memory-limit panel returns when an environment sets `GOMEMLIMIT`.

[`grafana-tenant.yml`](../../../../devops/ansible/grafana-tenant.yml) pushes one dashboard file and removes the three retired ones from the platform in the same run. Grafana deletes a provisioned dashboard whose file is gone at its next rescan (`handleMissingDashboardFiles` in Grafana 13.4.0's dashboard file reader, with `disableDeletion` unset), so the three uids — `markpost-http`, `markpost-runtime`, `markpost-delivery` — are not reused.

## Verification

- `python3 scripts/check_grafana_files.py --tree devops/ansible/files/grafana/provisioning` passes with one dashboard and twelve rules in four groups; every rule's `panelId` is a panel of that dashboard.
- `python3 scripts/check_grafana_files_test.py`: nine tests pass.
- `python3 scripts/check_grafana_files.py --smoke --image grafana/grafana:13.4.0`: Grafana 13.4.0, the platform's image, loads exactly the one dashboard and the twelve rules.
- A local stack — Grafana 13.4.0, VictoriaMetrics, VictoriaLogs and the VictoriaLogs datasource plugin — fed six hours of synthetic telemetry for three environments and rendered with Playwright: an ERROR count of 15 colors red against the 10 threshold, the threshold lines draw, `?viewPanel=31` opens a goroutines panel inside a collapsed Runtime row, two selected environments narrow the logs queries, and the Alerts tile lists the rules that are firing. `GET /api/prometheus/grafana/api/v1/rules?dashboard_uid=markpost-overview` returns exactly the twelve rules.
- Not verified here: the push to the platform — the playbook proves the tree on the platform's own image before it writes — and the level column of the logs panel, which the datasource's level rules own, the platform's configuration.

## Alternatives considered

**Keep four dashboards and link them.** Dashboard links carrying the environment and the time range make each switch one click. Lost: the switch itself — one picker and one time range is what removes it, and a link only shortens it.

**Tabs instead of rows.** Lost: tabs show one section at a time, so reading the request rate against the delivery backlog means switching again; a collapsed row already keeps an unopened section free of queries.

**The panel's "Alerts linked to this dashboard" option.** Tried first. Lost: on Grafana 13.4.0 it is always empty, for the reason above; the folder label scopes the tile without depending on that annotation.

**One row per environment.** Lost: with all environments selected it triples every row, and the strip already puts the environments side by side.

**Aggregate all environments by route only.** Lost: one line mixing environments cannot attribute a slow or failing route; the picker narrows to one environment when a route needs attributing.

**Auto grid, Grafana's default layout since 13.3.** Lost: the dashboard is hand-written JSON, and the checker and the smoke prove the classic grid it already ships; auto grid would put an untested shape on the push path.

## Consequences

Bought: one page answers whether anything is wrong and where. Twenty-one panels replace twenty-three, and three gaps closed: the CDN purge failures rule has its panel, the ERROR log rate alert lands beside the records to read, and the firing alerts are the first thing the page shows. The open part of the page holds sixteen panels — the strip and the two open rows.

What it costs and leaves open:

- **A quiet ERROR logs tile reads "No data".** A `stats` query over no matching record returns no row, so the count is zero exactly when the tile shows nothing.
- **The Alerts tile rests on the `grafana_folder` label.** The folder is `markpost` by the tenant contract; a folder renamed on the platform would empty the tile.
- **Three retired uids.** `markpost-http`, `markpost-runtime` and `markpost-delivery` are never reused.
- **Five instruments are on no dashboard.** `go.config.gogc`, `go.processor.limit`, `go.memory.limit` and the two body-size histograms stay in the inventory for the JSON APIs and [`metrics.md`](../../../../docs/metrics.md).
