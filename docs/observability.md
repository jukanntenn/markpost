# Observability

English | [中文](observability.zh.md)

markpost emits logs, traces and metrics from one producer side into either OTLP or local JSONL files. This page covers the two export modes, the logging rules, the trace and metric wiring, and how to query the telemetry. The receiving stack, its transport and exposure are owned by [the OTLP observability stack RFC](../.agents/rfcs/implemented/process/2026-09-19-otlp-observability-stack.md) and [the frp transport RFC](../.agents/rfcs/implemented/process/2026-09-19-otlp-transport-frp-exposure.md); the generated metric inventory is [metrics.md](metrics.md).

## Two export modes

`OTEL_EXPORTER_OTLP_ENDPOINT` selects the mode. With it set, all three pillars export OTLP/HTTP with gzip to the collector, configured by the standard `OTEL_EXPORTER_OTLP_*` variables (headers carry the bearer token) and `OTEL_SERVICE_NAME`. Without it the process runs the files-only pipeline — stdout exporters into rotated JSONL files — the mode the loadtest and capacity tooling reads. Instrumentation is identical in both modes; only the exporters differ.

In OTLP mode the app log file is still written, as the crash channel, so evidence survives a collector or tunnel outage; the trace and metric files exist only in file mode.

| Pillar      | Collection                                                                                        | OTLP mode                                                                  | File mode                             |
| ----------- | ------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------- | ------------------------------------- |
| **Logs**    | `log/slog` plus a handler that copies `trace_id` and `span_id` from the context into every record | fan-out: file handler and an `otelslog` bridge into the OTLP logs pipeline | file handler into `app-*.jsonl`       |
| **Traces**  | OTel Go SDK plus `otelgin.Middleware` for HTTP spans                                              | `otlptracehttp`                                                            | `stdouttrace` into `traces-*.jsonl`   |
| **Metrics** | OTel Go metric SDK plus contrib runtime auto-collection                                           | `otlpmetrichttp`, 60 s periodic reader                                     | `stdoutmetric` into `metrics-*.jsonl` |

The OTel Logs SDK is reached only through the `otelslog` bridge, never called directly, and no third-party slog-OTel bridge is used.

## Logging

### Rotation

All log files share one timberjack policy: rotate at 00:00 local time, cut mid-day at 100 MB, keep 14 backups, delete files older than 30 days (the stricter limit wins), zstd-compress rotated files, and name backups to millisecond precision so a size-triggered cut cannot collide with the daily one.

### Levels and call sites

- **Error**: unexpected errors, panics, boundary errors that are not `service.Error`, unknown error codes.
- **Warn**: recoverable anomalies — rate limiting, degradation, retries.
- **Info**: lifecycle events (startup, shutdown, config load) and key business events (post creation, login, delivery dispatch).
- **Debug**: development detail, off in production unless debug is enabled.

Service-layer errors are not logged one by one; logging happens at the boundary where they surface. `apierr.RespondError` logs a non-`service.Error` or unknown code with `slog.ErrorContext` and trace fields, and the fallback middleware records a recovered panic with `slog.ErrorContext`, method and path. **Every request-scoped log call uses the `*Context` form** (`slog.InfoContext`, `s.logger().InfoContext`); a context-less call breaks trace correlation in both channels and is a defect.

### Sensitive data that is never logged

- Passwords, plaintext or hashed.
- JWT tokens, access or refresh.
- OAuth client secrets.
- Post key values in production logs.
- Full request bodies, which may carry user content.

### Fatal startup errors

Fatal applies only to unrecoverable startup errors: config loading, database connection, observability initialization, trusted-proxy configuration, recurring jobs and the server bind. `cmd/server/main.go` exits through `log.Fatalf` for those, and a serve failure in the server goroutine logs `slog.Error` and calls `os.Exit(1)`.

### trace↔log correlation

The custom slog handler copies the active span context from the request context into every record as `trace_id` and `span_id`; in OTLP mode the `otelslog` bridge does the same for the exported copy, and both channels share the same level. VictoriaLogs indexes `trace_id` as a first-class field, so a log line's `trace_id` resolves to the trace.

## Traces

`otelgin.Middleware("markpost")` creates a span for every HTTP request automatically, recording method, route, status code and latency; these automatic spans are the only spans markpost emits — there is no `tracer.Start` call in the codebase.

Sampling is `ParentBased(AlwaysOn)` in both modes: everything is sampled, which a single service with no cross-service propagation can afford. Switching to `ParentBased(TraceIDRatioBased(...))` is a one-line change if QPS grows; collector-side tail sampling is the escalation after that.

## Metrics

A 60-second periodic reader flushes to the collector in OTLP mode or to the metrics file in file mode. Instrument names follow OTel semantic conventions, dot-separated like `http.server.request.duration`, not the underscore style.

The inventory — names, types, units, attributes, adapter methods, call sites, dead-instrument marking, and the version-anchored otelgin and contrib-runtime sections — is generated from the instrument declarations into [metrics.md](metrics.md) by `backend/tools/metricsdoc` (`go generate ./...` in `backend/`); edit the source, not the doc. Counters emit their first data point only on first increment, so dashboards and alerts must not assume a series exists before the first business event.

## Initialization wiring

At startup `cmd/server/main.go` builds the three timberjack loggers (app, traces, metrics), calls `observability.Init` — which builds the OTLP or stdout exporters, installs the tracer and meter providers and starts the contrib runtime instrumentation — installs the default slog logger through `providers.InstallSlogDefault` with the configured level, and registers `otelgin.Middleware("markpost")` on the Gin engine. On SIGINT or SIGTERM it flushes the exporters and closes the loggers through `providers.Shutdown`.

## Consuming the telemetry

The stores' HTTP JSON APIs are the query interface — also what AI agents consume — with Grafana for humans:

```bash
# metrics — Prometheus querying API on VictoriaMetrics
curl -s 'http://<vm>:8428/api/v1/query?query=markpost.posts.created_total'
# logs — LogsQL on VictoriaLogs (trace_id is an indexed field)
curl -s 'http://<vl>:9428/select/logsql/query?query={service.name="markpost"}'
# traces — Jaeger REST API
curl -s 'http://<jaeger>:16686/api/traces?service=markpost&limit=1'
```

File-mode output stays JSONL, one JSON object per line, analysable with `jq` during loadtest post-mortems.
