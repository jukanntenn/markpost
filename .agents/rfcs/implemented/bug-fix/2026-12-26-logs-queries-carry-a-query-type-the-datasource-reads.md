# RFC: Logs queries carry a query type the logs datasource reads

Status: implemented

English | [中文](2026-12-26-logs-queries-carry-a-query-type-the-datasource-reads.zh.md)

## Problem

The `markpost-error-log-rate` rule was provisioned paused, and had been for as long as the tenant files have existed. Grafana answered every attempt to evaluate it with `input data must be a wide series but got type long`, recorded as the logs datasource emitting integer frames that the alert expressions reject; the HTTP dashboard's ERROR-trend panel was to keep the rate visible meanwhile. The log store — ERROR records, the one signal in these files that reads it — alerted nowhere.

The panel did not either. It carried the same query as the rule and drew a frame of `Time`, `Line` and `id`: log lines, no numbers.

The number type was never the defect. Both the rule and the panel carried `queryType: range`. The logs datasource plugin reads four types — `instant`, `stats`, `statsRange` and `hits` (`pkg/plugin/query.go`; 0.32.0 on the platform) — and under any other value it takes its default branch and runs the query as an instant logs query, whatever pipes the expression carries. The stats pipe comes back as log lines: string frames, which the server-side expressions refuse before a reduce or a threshold can read them. A `stats` response, by the plugin's own code, is typed `numeric-multi` — a wide series. Nothing named the bad value: Grafana takes the file, the plugin keeps it, and only the evaluation fails.

## Decision

**A logs query names a type the plugin reads.** [`scripts/check_grafana_files.py`](../../../../scripts/check_grafana_files.py) holds every query against the logs datasource — a dashboard target, a rule's data entry — to `instant`, `stats`, `statsRange` and `hits`. Another value, or none, is a finding before a push.

**The ERROR-log-rate rule is a `stats` query, and it evaluates.** Its expression is `service.name:~"markpost(-dev|-staging)?" severity_text:ERROR | stats by (service.name) count() as n` under `queryType: stats`: one series for each service that logged an ERROR in the window. The window is the rule's `relativeTimeRange` — five minutes — which the plugin turns into the query's `start` and `end`. A reduce node takes each series' last value, a threshold node compares it with 10, and `condition` names the threshold. A service with no ERROR record returns no series, and `noDataState: OK` leaves that quiet. The rule is unpaused at warning severity for five minutes; its alert instance carries the service's label, and the summary names it.

**The ERROR-trend panel is a `statsRange` query.** `… | stats by (_time:1m, deployment.environment.name) count() as n`: one line per environment, and a number on every point.

## Verification

- `/api/ds/query` on the platform: `stats` and `statsRange` return `Time` and a number field, and a reduce and a threshold over them return values; `range` returns `Time`, `Line` and `id`, and the same expressions fail on it.
- Two throwaway rules in a scratch folder on the platform, neither able to notify: the rule's own query evaluated at health `ok` and found no data; the same shape counting every level went pending with one instance per service, `markpost-dev` and `markpost-staging`. Both rules and the folder were deleted afterwards.
- After the push the provisioned rule evaluates: inactive, health `ok`, unpaused. A browser session on the HTTP dashboard loads the panel with no query error.
- `python3 scripts/check_grafana_files_test.py`: two cases plant `range` in a rule and a missing type in a dashboard target; a third accepts `stats` and `statsRange`.

## Alternatives considered

**Keep the rule paused until the plugin ships numeric frames.** The plugin ships them — a stats response has been typed `numeric-multi` in its code all along. What it never read was `range`; waiting on a release fixes nothing, and leaves the log store outside the alert inventory.

**A float-coercing pipe in the query** (`| stats … as n | math n + 0.0`). Tried on the platform: the frame still came from the logs branch and was still rejected. The type of the values was not the defect.

**Record the error rate in vmalert, as a metric the Prometheus rules read.** It makes one rule into a component the platform owns; the [tenant contract](../process/2026-12-06-grafana-tenant-contract.md) already turned that down, and the rule needs none once it asks for `stats`.

**An ERROR counter emitted by the backend.** It would put the signal under the metric inventory, at the price of a counter on the logger's hot path for a value the log store already holds.

**One total across the services.** The alert could not say which service is logging errors; grouping by `service.name` costs nothing.

## Consequences

The log store is in the alert inventory: ten ERROR records in five minutes from one markpost service page as a warning, and the markpost dashboard's Logs row shows the rate per environment.

What it costs and leaves open:

- **Quiet is NoData, not zero.** A service that logs nothing in five minutes has no series. That is right for this rule — a silent pipeline is the [telemetry-gap rules'](2026-12-25-telemetry-gap-rules-key-on-an-emitted-metric.md) to catch.
- **The window lives in `relativeTimeRange`, not in the expression.** A reader who edits the LogsQL finds the window unchanged; `from` is where it is set.
- **The gate lists the types of plugin 0.32.0.** A release that renames or adds one is a change here, and the check fails loudly on a type it does not know.
