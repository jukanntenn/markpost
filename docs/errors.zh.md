# 错误处理

[English](errors.md) | 中文

本文定义错误如何在后端流转并变成 HTTP 响应：分层契约、`service.Error` 与 `ErrCode` 模型、共享错误码、请求校验，以及 `apierr` 边界。本地化消息渲染由 [localization.zh.md](localization.zh.md) 负责；限流响应头由 [rate-limiting.zh.md](rate-limiting.zh.md) 负责。

## 设计原则

- **错误只在边界转换**：错误在产生它的地方保持纯净，只在跨层时转换形态；不层层包装、不层层加文字。
- **不吞错**：每个错误都有归宿——要么转成已知错误码，要么记录日志后兜底。
- **不重复包装**：语义错误码由最了解上下文的方法一次性确定，上层直接上抛。
- **防御性编程**：进入 handler 的参数应当合理；service 及以下适度校验，即使漏校验也不会触发底层裸错误。
- **永不 panic**：错误处理链路保证客户端收到格式正确的 `ErrorResponse`（见文末兜底层）。

## 分层流转

`infra` 把存储错误映射为领域哨兵错误；`service` 把哨兵错误转成 `service.Error`；handler 与中间件把错误交给 `apierr`；`apierr` 写出 HTTP 响应。

## 分层契约

### infra 层

- GORM 只设置 `NowFunc`（按配置的数据库时区打时间戳）打开；未启用 `TranslateError`，因此驱动错误保持为原始 GORM/Postgres 错误。
- infra helper 把 `gorm.ErrRecordNotFound` 映射为调用方传入的领域哨兵错误，其余错误用 `fmt.Errorf("%s: %w", label, err)` 包装，在错误上保留失败操作的 label。
- `backend/internal/domain/errors.go` 定义共享哨兵错误：`ErrNotFound`、`ErrEmailTaken`、`ErrUsernameTaken`、`ErrNoPassword`、`ErrBadPassword`。仓储以包装形式返回它们；调用方用 `errors.Is` 匹配。

### domain 层

domain 包只拥有跨领域哨兵错误（`ErrNotFound` 以及上面的用户管理哨兵错误），作为仓储与 service 之间的稳定契约。领域特定的业务失败——渠道不存在、关键词表达式格式错误——在 domain 包中没有哨兵错误；由 service 层根据上下文识别并返回 `service.Error`。

### service 层

- 调用仓储后，service 用 `errors.Is` 匹配领域哨兵错误——`domain.ErrNotFound`、`domain.ErrEmailTaken`、`domain.ErrUsernameTaken`，而不是 `gorm.ErrRecordNotFound`——并把它们转成 `service.Error`。`service.WrapNotFoundOrInternal` 是共享的 not-found 或 internal 判定助手。
- 意外错误原样透传；由 `apierr` 记录日志并渲染 500 `internal`。
- 当 service 方法调用返回 `service.Error` 的内部方法时，外层方法直接上抛、不重复包装；错误码由拥有上下文的方法一次性确定。
- service 错误不逐个记录日志；在错误浮出的边界处记录。

### handler 层

handler 绑定请求、调用 service，并把任何错误交给 `apierr.RespondError`；它不重复包装 service 错误。binding 失败由 `handleBindingError` 先转成 `service.Error`，再到达 `apierr`。

### apierr 层

`apierr.RespondError` 是 handler 与中间件返回错误响应的唯一入口。`service.Error` 按其 `ErrCode` 自带的 HTTP 状态码与本地化消息渲染，校验详情以逐字段 `errors` 数组呈现；`Data` 中的动态 `RetryAfter` 值会变成 `Retry-After` 响应头。其他任何错误都用 `slog.ErrorContext`（携带请求的 trace 上下文）记录，并渲染为 500 `internal`。中间件使用 `abortWithError`，它经由 `apierr` 响应并中止链路。

## service.Error 与 ErrCode

`service.Error` 携带 `Code *ErrCode`、`Description`（面向开发者，永不发给客户端）、`Err`（被包装的原因，通过 `Unwrap` 暴露）、`Details []FieldDetail`（字段校验错误）以及 `Data map[string]any`（动态 i18n 模板数据，如 `Minutes`，以及 `RetryAfter` 之类的 handler 取值）。构造器有 `New`、`Wrap`、`WithDetails`、`WithData`、`NewValidation` 与 `WrapNotFoundOrInternal`。

`ErrCode` 是包级指针单例，自带 `Value`、`HTTP`、`Message *i18n.Message`、可选的 `Placeholder` 与可选的 `ParamProvider func() string`；`MarshalJSON` 渲染其字符串值。`FieldDetail` 持有 `Field`（JSON/表单字段名）、`Code` 与 `Param`（规则参数）。

## 错误码组织

共享错误码位于 `backend/internal/service/errors.go`；领域专属错误码位于 `backend/internal/service/<domain>/errors.go`（`auth`、`post`、`delivery`、`admin`），因此一个域的值、HTTP 状态码与英文消息定义在同一个文件里。错误码按 `.Value` 或 `.HTTP` 比较。阈值来自运行时配置或策略的错误码使用 `ParamProvider`：文章大小类错误码取配置的限额，auth 密码策略类错误码返回 8 和 72。

### 共享错误码

| ErrCode             | Value             | HTTP | 含义                                            |
| ------------------- | ----------------- | ---- | ----------------------------------------------- |
| `ErrInternal`       | `internal`        | 500  | 意外的内部服务器错误                            |
| `ErrValidation`     | `validation`      | 422  | 请求字段校验失败                                |
| `ErrInvalidRequest` | `invalid_request` | 400  | 请求格式错误（反序列化失败、空 body、类型错误） |
| `ErrNotFound`       | `not_found`       | 404  | 资源不存在                                      |
| `ErrUnauthorized`   | `unauthorized`    | 401  | 未认证                                          |
| `ErrForbidden`      | `forbidden`       | 403  | 权限不足                                        |
| `ErrConflict`       | `conflict`        | 409  | 资源冲突（重复创建）                            |
| `ErrRateLimited`    | `rate_limited`    | 429  | 触发限流或锁定                                  |

### 字段校验错误码

| ErrCode             | Value             | HTTP | Placeholder | 含义                          |
| ------------------- | ----------------- | ---- | ----------- | ----------------------------- |
| `ErrRequired`       | `required`        | 422  | —           | 字段必填                      |
| `ErrMinLength`      | `min_length`      | 422  | `Min`       | 低于最小长度                  |
| `ErrMaxLength`      | `max_length`      | 422  | `Max`       | 超过最大长度                  |
| `ErrLength`         | `length`          | 422  | `Len`       | 长度不符                      |
| `ErrEmail`          | `invalid_email`   | 422  | —           | 邮箱格式错误                  |
| `ErrOneOf`          | `not_one_of`      | 422  | `OneOf`     | 值不在允许集合内              |
| `ErrFieldViolation` | `field_violation` | 422  | `Param`     | 未知 validator tag 的通用兜底 |

所有字段校验错误码都映射 422。`ErrTitleSize`（422，`title_too_long`）、`ErrBodySize`（422，`body_too_large`）与 `ErrEmailSize`（422，`email_too_large`）是 post 域错误码，使用 `ParamProvider` 提供配置的最大值。

## API 错误响应

响应体为 `{ "code", "message", "errors" }`：`code` 稳定且机器可读，`message` 按请求本地化，`errors` 只出现在携带字段详情的校验响应中。校验响应示例如下：

```json
{
  "code": "validation",
  "message": "Request validation failed",
  "errors": [
    {
      "field": "new_password",
      "code": "min_length",
      "message": "new_password must be at least 8 characters"
    }
  ]
}
```

## 请求校验

### binding 错误分类

| 阶段                                           | 错误类型                                                  | 处理                                  |
| ---------------------------------------------- | --------------------------------------------------------- | ------------------------------------- |
| JSON 反序列化（语法错误、类型不匹配、空 body） | `*json.SyntaxError`、`*json.UnmarshalTypeError`、`io.EOF` | 400 `invalid_request`                 |
| 结构体校验                                     | `validator.ValidationErrors`                              | 422 `validation`，带逐字段 `errors[]` |
| 其他一切，包括 `binding.SliceValidationError`  | 其他 binding 错误                                         | 400 `invalid_request`                 |

`handleBindingError` 恰好有两个分支：`validator.ValidationErrors` 经 `ParseBindingErrors` 变成 422 `validation`；其余所有 binding 错误都变成 400 `invalid_request`。这一区分是语义性的：`invalid_request` 表示请求体无法解析；`validation` 表示能解析，但字段值违反规则。

### 字段名解析与 tag 注册表

`backend/cmd/server/validators.go` 中的 `RegisterValidators` 注册自定义规则（`titlesize`、`bodysize`、`emailsize`）以及把结构体字段解析为 `json`/`form` tag 名的 `RegisterTagNameFunc`。`ParseBindingErrors` 仍会先对请求类型运行 `resolveFieldName`，再通过 `tagRegistry` 映射每个字段错误：`required`、`min`、`max`、`len`、`email`、`oneof`、`titlesize`、`bodysize`、`emailsize`。未知 tag 回退到 `ErrFieldViolation`，使用通用 `Param` 占位符。当 `fe.Param()` 为空且错误码带有 `ParamProvider`（自定义大小规则与密码策略错误码）时，由 provider 提供运行时阈值。validator 自带的翻译机制不采用：消息统一经由 `ErrCode` 流转，客户端才能拿到结构化的 code、field 与 param（见 [localization.zh.md](localization.zh.md)）。

## 中间件错误处理

### panic 恢复

`Fallback` 安装在 otelgin 与 i18n 本地化器之后，恢复任何 panic，用 `slog.ErrorContext` 记录，并通过 `apierr` 响应 500 `internal`；客户端总能收到格式正确的 `ErrorResponse`。

### 限流与锁定

429 响应使用 `ErrRateLimited`；限流中间件设置以秒计的 `Retry-After`，`account_locked` 在 `Error.Data` 中携带 `RetryAfter`，由 `apierr` 输出同一个响应头。层级与响应头见 [rate-limiting.zh.md](rate-limiting.zh.md)。

## 故障定位

infra 的 label 指明失败的操作；错误本身不携带 trace 标识符。后端不创建手工子 span：otelgin 为每个 HTTP 请求记录一个 span，到达 `apierr` 的意外错误连同请求的 trace 上下文、方法与路径一起记录，因此 `app-*.jsonl` 中的 `trace_id` 能关联到该请求 span。`service.Error.Description` 携带面向开发者的领域上下文，永不发给客户端。详见 [observability.zh.md](observability.zh.md)。

## 兜底层

- 未知 validator tag → `ErrFieldViolation` 加通用 `Param` 占位符。
- 没有 `json` 或 `form` tag 的结构体字段 → Go 字段名。
- 缺少 locale 消息 → `ErrCode` 内嵌的英文 `Other` 文本，渲染永不失败。
- 任何 panic → 由 `Fallback` 恢复并渲染为 500 `internal`。

## 测试约定

- service 测试断言 `errors.As(err, &service.Error{})`，再检查 `Code.Value` 与 `Code.HTTP`。
- handler 测试断言 HTTP 状态码与 `ErrorResponse` JSON 结构（`code`、`message`、`errors`）。
- binding 测试覆盖每个 validator tag、JSON 反序列化错误以及嵌套结构体字段名解析。
