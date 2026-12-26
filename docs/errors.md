# Error handling

English | [中文](errors.zh.md)

This page defines how errors move through the backend and become HTTP responses: the layer contracts, the `service.Error` and `ErrCode` model, the shared error codes, request validation, and the `apierr` boundary. Localized message rendering belongs to [localization.md](localization.md); rate-limit headers to [rate-limiting.md](rate-limiting.md).

## Design principles

- **Errors transform only at boundaries**: an error stays pure where it originates and changes shape only when crossing layers; no wrapping or text is added at every level.
- **Never swallow an error**: every error has a destination — either a known error code, or a logged fallback.
- **No double wrapping**: the semantic code is decided once, by the method with the most context; upper layers re-raise directly.
- **Defensive programming**: parameters reaching a handler are expected to be sound; service layers and below validate moderately, and a missed check never triggers a raw low-level error.
- **Never panic**: the error-handling chain guarantees the client receives a well-formed `ErrorResponse` (see the fallback layers below).

## Layered flow

`infra` maps storage errors to domain sentinels; `service` converts sentinels into `service.Error`; handlers and middleware forward errors to `apierr`; `apierr` writes the HTTP response.

## Layer contracts

### Infra layer

- GORM is opened with only `NowFunc` set (stamping times in the configured database timezone); `TranslateError` is not enabled, so driver errors stay raw GORM/Postgres errors.
- Infra helpers map `gorm.ErrRecordNotFound` to the caller-supplied domain sentinel and otherwise wrap with `fmt.Errorf("%s: %w", label, err)`, keeping the failing operation label on the error.
- `backend/internal/domain/errors.go` defines the shared sentinels: `ErrNotFound`, `ErrEmailTaken`, `ErrUsernameTaken`, `ErrNoPassword`, `ErrBadPassword`. Repositories return them wrapped; callers match them with `errors.Is`.

### Domain layer

The domain package owns only cross-domain sentinels (`ErrNotFound` and the user-management sentinels above) as the stable contract between repository and service. Domain-specific business failures — a missing channel, a malformed keyword expression — get no sentinel in the domain package; the service layer recognizes them from context and returns a `service.Error`.

### Service layer

- After a repository call, the service matches domain sentinels with `errors.Is` — `domain.ErrNotFound`, `domain.ErrEmailTaken`, `domain.ErrUsernameTaken`, never `gorm.ErrRecordNotFound` — and converts them to `service.Error`. `service.WrapNotFoundOrInternal` is the shared not-found-or-internal helper.
- Unexpected errors pass through raw; `apierr` logs them and renders 500 `internal`.
- When a service method calls an internal method that returns a `service.Error`, the outer method re-raises it without re-wrapping; the error code is decided once, by the method that has the context.
- Service errors are not logged one by one; logging happens at the boundary where the error surfaces.

### Handler layer

A handler binds the request, calls the service, and hands any error to `apierr.RespondError`; it does not re-wrap service errors. A binding failure is converted to a `service.Error` by `handleBindingError` before reaching `apierr`.

### apierr layer

`apierr.RespondError` is the single entry point for error responses from handlers and middleware. A `service.Error` renders at the HTTP status and localized message carried by its `ErrCode`, with a per-field `errors` array for validation details; a dynamic `RetryAfter` value in `Data` becomes the `Retry-After` header. Any other error is logged with `slog.ErrorContext` (carrying the request's trace context) and rendered as 500 `internal`. Middleware uses `abortWithError`, which responds through `apierr` and aborts the chain.

## service.Error and ErrCode

`service.Error` carries `Code *ErrCode`, `Description` (developer-facing, never sent to the client), `Err` (wrapped cause, exposed through `Unwrap`), `Details []FieldDetail` (field validation errors), and `Data map[string]any` (dynamic i18n template data such as `Minutes`, and handler values such as `RetryAfter`). Constructors are `New`, `Wrap`, `WithDetails`, `WithData`, `NewValidation`, and `WrapNotFoundOrInternal`.

`ErrCode` is a package-level pointer singleton carrying its own `Value`, `HTTP`, `Message *i18n.Message`, optional `Placeholder`, and optional `ParamProvider func() string`; `MarshalJSON` renders the string value. `FieldDetail` holds `Field` (JSON/form field name), `Code`, and `Param` (the rule parameter).

## Error code organization

Shared codes live in `backend/internal/service/errors.go`; domain-specific codes live in `backend/internal/service/<domain>/errors.go` (`auth`, `post`, `delivery`, `admin`), so a domain's value, HTTP status, and English message are defined in one file. Codes are compared by `.Value` or `.HTTP`. Codes whose threshold comes from runtime config or policy use `ParamProvider`: the post size codes pull the configured limits and the auth password-policy codes return 8 and 72.

### Shared error codes

| ErrCode             | Value             | HTTP | Meaning                                                           |
| ------------------- | ----------------- | ---- | ----------------------------------------------------------------- |
| `ErrInternal`       | `internal`        | 500  | unexpected internal server error                                  |
| `ErrValidation`     | `validation`      | 422  | request field validation failure                                  |
| `ErrInvalidRequest` | `invalid_request` | 400  | malformed request (deserialization failure, empty body, bad type) |
| `ErrNotFound`       | `not_found`       | 404  | resource does not exist                                           |
| `ErrUnauthorized`   | `unauthorized`    | 401  | not authenticated                                                 |
| `ErrForbidden`      | `forbidden`       | 403  | insufficient permission                                           |
| `ErrConflict`       | `conflict`        | 409  | resource conflict (duplicate creation)                            |
| `ErrRateLimited`    | `rate_limited`    | 429  | rate limit or lockout triggered                                   |

### Field-validation codes

| ErrCode             | Value             | HTTP | Placeholder | Meaning                                       |
| ------------------- | ----------------- | ---- | ----------- | --------------------------------------------- |
| `ErrRequired`       | `required`        | 422  | —           | field is required                             |
| `ErrMinLength`      | `min_length`      | 422  | `Min`       | below the minimum length                      |
| `ErrMaxLength`      | `max_length`      | 422  | `Max`       | above the maximum length                      |
| `ErrLength`         | `length`          | 422  | `Len`       | length does not match                         |
| `ErrEmail`          | `invalid_email`   | 422  | —           | malformed email address                       |
| `ErrOneOf`          | `not_one_of`      | 422  | `OneOf`     | value outside the allowed set                 |
| `ErrFieldViolation` | `field_violation` | 422  | `Param`     | generic fallback for an unknown validator tag |

All field-validation codes map to 422. `ErrTitleSize` (422, `title_too_long`), `ErrBodySize` (422, `body_too_large`), and `ErrEmailSize` (422, `email_too_large`) are post-domain codes that use `ParamProvider` for the configured maximum.

## API error responses

The response body is `{ "code", "message", "errors" }`: `code` is stable and machine-readable, `message` is localized for the request, and `errors` appears only on validation responses carrying field details. A validation response looks like this:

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

## Request validation

### Binding error classification

| Stage                                                          | Error type                                                | Handling                                   |
| -------------------------------------------------------------- | --------------------------------------------------------- | ------------------------------------------ |
| JSON deserialization (syntax error, type mismatch, empty body) | `*json.SyntaxError`, `*json.UnmarshalTypeError`, `io.EOF` | 400 `invalid_request`                      |
| Struct validation                                              | `validator.ValidationErrors`                              | 422 `validation` with per-field `errors[]` |
| Anything else, including `binding.SliceValidationError`        | other binding errors                                      | 400 `invalid_request`                      |

`handleBindingError` has exactly two branches: `validator.ValidationErrors` becomes 422 `validation` through `ParseBindingErrors`; every other binding error becomes 400 `invalid_request`. The split is semantic: `invalid_request` means the body could not be parsed; `validation` means it parsed but field values violate rules.

### Field-name resolution and tag registry

`RegisterValidators` in `backend/cmd/server/validators.go` registers the custom rules (`titlesize`, `bodysize`, `emailsize`) and a `RegisterTagNameFunc` that resolves struct fields to their `json`/`form` tag names. `ParseBindingErrors` still runs `resolveFieldName` over the request type before mapping each field error through `tagRegistry`: `required`, `min`, `max`, `len`, `email`, `oneof`, `titlesize`, `bodysize`, `emailsize`. An unknown tag falls back to `ErrFieldViolation` with the generic `Param` placeholder. When `fe.Param()` is empty and the code has a `ParamProvider` (the custom size rules and the password-policy codes), the provider supplies the runtime threshold. The validator's own translation mechanism is not used: messages flow through `ErrCode` so the client receives structured code, field, and param (see [localization.md](localization.md)).

## Middleware error handling

### Panic recovery

`Fallback`, installed after otelgin and the i18n localizer, recovers any panic, logs it with `slog.ErrorContext`, and responds 500 `internal` through `apierr`; the client always receives a well-formed `ErrorResponse`.

### Rate limiting and lockout

429 responses use `ErrRateLimited`; the rate-limit middleware sets `Retry-After` in seconds, and `account_locked` carries `RetryAfter` in `Error.Data` so `apierr` emits the same header. Tiers and headers are in [rate-limiting.md](rate-limiting.md).

## Fault localization

Infra labels name the failing operation; errors themselves carry no trace identifiers. The backend creates no manual child spans: otelgin records one span per HTTP request, and an unexpected error reaching `apierr` is logged with the request's trace context plus method and path, so the `trace_id` in `app-*.jsonl` correlates to that request span. `service.Error.Description` carries developer-facing domain context that never reaches the client. See [observability.md](observability.md).

## Fallback layers

- Unknown validator tag → `ErrFieldViolation` with the generic `Param` placeholder.
- Struct field without a `json` or `form` tag → the Go field name.
- Missing locale message → the `ErrCode`'s embedded English `Other` text, so rendering never fails.
- Any panic → recovered by `Fallback` and rendered as 500 `internal`.

## Testing conventions

- Service tests assert `errors.As(err, &service.Error{})` and then check `Code.Value` and `Code.HTTP`.
- Handler tests assert the HTTP status code and the `ErrorResponse` JSON structure (`code`, `message`, `errors`).
- Binding tests cover each validator tag, JSON deserialization errors, and nested-struct field-name resolution.
