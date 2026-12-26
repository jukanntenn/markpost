# 可观测性

[English](observability.md) | 中文

markpost 从单一的产出端发出日志、链路与指标，送往 OTLP 或本地 JSONL 文件。本页说明两种导出模式、日志规则、链路与指标的装配方式，以及如何查询遥测数据。接收端的栈、传输方式与对外暴露由 [OTLP 可观测性栈 RFC](../.agents/rfcs/implemented/process/2026-09-19-otlp-observability-stack.zh.md) 与 [frp 传输 RFC](../.agents/rfcs/implemented/process/2026-09-19-otlp-transport-frp-exposure.zh.md) 负责；生成的指标清单见 [metrics.zh.md](metrics.zh.md)。

## 两种导出模式

由 `OTEL_EXPORTER_OTLP_ENDPOINT` 选择模式。设置了它，三大支柱都以 OTLP/HTTP 加 gzip 导出到 collector，由标准的 `OTEL_EXPORTER_OTLP_*` 变量（其中 headers 携带 bearer token）与 `OTEL_SERVICE_NAME` 配置。未设置时，进程走纯文件流水线——stdout exporter 写入轮转的 JSONL 文件——这也是压测与容量分析工具读取的模式。两种模式下插桩完全一致，只有 exporter 不同。

OTLP 模式下仍会写应用日志文件，作为崩溃通道，使证据在 collector 或隧道故障时得以保留；链路与指标文件只在文件模式下存在。

| 支柱     | 采集                                                                         | OTLP 模式                                              | 文件模式                              |
| -------- | ---------------------------------------------------------------------------- | ------------------------------------------------------ | ------------------------------------- |
| **日志** | `log/slog` 加一个把上下文中的 `trace_id` 与 `span_id` 复制到每条记录的处理器 | 扇出：文件处理器与进入 OTLP 日志流水线的 `otelslog` 桥 | 文件处理器写入 `app-*.jsonl`          |
| **链路** | OTel Go SDK 加用于 HTTP span 的 `otelgin.Middleware`                         | `otlptracehttp`                                        | `stdouttrace` 写入 `traces-*.jsonl`   |
| **指标** | OTel Go 指标 SDK 加 contrib runtime 自动采集                                 | `otlpmetrichttp`，60 秒周期读取器                      | `stdoutmetric` 写入 `metrics-*.jsonl` |

OTel Logs SDK 只通过 `otelslog` 桥使用，从不直接调用；也没有使用第三方 slog-OTel 桥。

## 日志

### 轮转

所有日志文件共用同一套 timberjack 策略：每天本地时间 00:00 轮转，单日中途超过 100 MB 时切分，保留 14 个备份，删除超过 30 天的文件（两个限制取更严格者），对轮转后的文件做 zstd 压缩，备份文件名精确到毫秒，使按大小触发的切分不会与每日轮转重名。

### 级别与调用位置

- **Error**：意外错误、panic、不是 `service.Error` 的边界错误、未知错误码。
- **Warn**：可恢复的异常——限流、降级、重试。
- **Info**：生命周期事件（启动、关闭、配置加载）与关键业务事件（创建文章、登录、推送派发）。
- **Debug**：开发细节，生产环境除非开启 debug 否则关闭。

服务层错误不逐条记录日志，而是在其暴露的边界记录。`apierr.RespondError` 遇到非 `service.Error` 或未知错误码时用 `slog.ErrorContext` 记录并带上 trace 字段，兜底中间件用 `slog.ErrorContext` 记录恢复的 panic、方法与路径。**所有请求范围内的日志调用都使用 `*Context` 形式**（`slog.InfoContext`、`s.logger().InfoContext`）；不带上下文的调用会破坏两个通道的 trace 关联，属于缺陷。

### 永不记录的敏感数据

- 密码，无论明文还是哈希。
- JWT token，无论 access 还是 refresh。
- OAuth client secret。
- 生产日志中的 Post Key 值。
- 完整请求体，其中可能包含用户内容。

### 启动致命错误

致命退出只用于不可恢复的启动错误：配置加载、数据库连接、可观测性初始化、可信代理配置、定时任务与服务监听绑定。`cmd/server/main.go` 对这些错误使用 `log.Fatalf` 退出；服务 goroutine 中 Serve 失败时先用 `slog.Error` 记录，再调用 `os.Exit(1)`。

### trace 与日志的关联

自定义 slog 处理器把请求上下文中的活动 span 上下文以 `trace_id` 与 `span_id` 写入每条记录；OTLP 模式下 `otelslog` 桥对导出的副本做同样的事，两个通道使用同一日志级别。VictoriaLogs 把 `trace_id` 作为一等字段建索引，因此日志行的 `trace_id` 可以直接定位到对应链路。

## 链路

`otelgin.Middleware("markpost")` 为每个 HTTP 请求自动创建一个 span，记录方法、路由、状态码与耗时；这些自动 span 就是 markpost 发出的全部 span——代码库中没有任何 `tracer.Start` 调用。

两种模式的采样策略都是 `ParentBased(AlwaysOn)`：全部采样，对没有跨服务传播的单一服务来说完全可以承受。若 QPS 增长，改成 `ParentBased(TraceIDRatioBased(...))` 只需一行；再往上则是在 collector 侧做尾部采样。

## 指标

60 秒周期的读取器在 OTLP 模式下把数据送到 collector，在文件模式下写入指标文件。指标名遵循 OTel 语义约定，使用点号分隔（如 `http.server.request.duration`），而不是下划线风格。

指标清单——名称、类型、单位、属性、适配方法、调用点、死指标标记，以及带版本锚定的 otelgin 与 contrib runtime 章节——由 `backend/tools/metricsdoc` 根据指标声明生成到 [metrics.zh.md](metrics.zh.md)（在 `backend/` 中运行 `go generate ./...`）；要改就改源码，不改文档。计数器只在首次自增时产生第一个数据点，因此仪表盘和告警规则不能假定某个序列在首次业务事件之前就已存在。

## 初始化装配

启动时 `cmd/server/main.go` 先创建三个 timberjack 日志器（app、traces、metrics），再调用 `observability.Init`——它构建 OTLP 或 stdout exporter、安装 tracer 与 meter provider，并启动 contrib runtime 采集——随后通过 `providers.InstallSlogDefault` 按配置的级别安装默认 slog 日志器，并在 Gin 引擎上注册 `otelgin.Middleware("markpost")`。收到 SIGINT 或 SIGTERM 时，通过 `providers.Shutdown` 刷新 exporter 并关闭日志器。

## 消费遥测数据

各存储的 HTTP JSON API 是查询接口——AI agent 也使用它——人则通过 Grafana：

```bash
# metrics — Prometheus querying API on VictoriaMetrics
curl -s 'http://<vm>:8428/api/v1/query?query=markpost.posts.created_total'
# logs — LogsQL on VictoriaLogs (trace_id is an indexed field)
curl -s 'http://<vl>:9428/select/logsql/query?query={service.name="markpost"}'
# traces — Jaeger REST API
curl -s 'http://<jaeger>:16686/api/traces?service=markpost&limit=1'
```

文件模式的输出仍是 JSONL，每行一个 JSON 对象，在压测复盘时可用 `jq` 分析。
