# Configuration

English | [中文](configuration.zh.md)

markpost loads one TOML configuration at startup. [`backend/config.example.toml`](../backend/config.example.toml) is the key reference — every key, its default, its environment variable, and the `[REQUIRED]`/`[OPTIONAL]` tag; this page owns the loading rules.

## File and precedence

The file format is TOML. The server reads the path given by `--config` / `-c`; an explicit path that does not exist fails startup. Without the flag it looks for `./config.toml` next to the binary, and a missing default file is not an error: built-in defaults plus environment variables are a complete configuration source.

Precedence, highest first: environment variable > TOML file > built-in default. Loading happens once per process (`sync.Once`), and the merged result is validated before the server starts; any validation failure aborts startup with the error.

## Environment variables

- Prefix `MARKPOST_`; a double underscore `__` separates nested keys: `server.port` → `MARKPOST_SERVER__PORT`, `oauth.github.client_id` → `MARKPOST_OAUTH__GITHUB__CLIENT_ID`.
- TOML keys are `snake_case`; environment variables are upper snake case: `post_key_length` → `MARKPOST_POST_KEY_LENGTH`.
- Duration values accept Go duration strings (`300ms`, `5s`, `1.5h`, `24h`, `720h`) in both TOML and environment variables; valid units are `ns`, `us`/`µs`, `ms`, `s`, `m`, `h`.
- Array fields (`trusted_proxies`, `allow_origins`, `allow_headers`, `expose_headers`) are configured in TOML; environment overrides are impractical for them.

## Validation

Config structs in `backend/internal/config` carry `go-playground/validator` tags, applied after all layers merge. Tags in use: `required` (non-empty), `gte=N` (minimum), `oneof=...` (closed set, e.g. the database driver), `omitempty` (skip when empty), `url` (valid URL), and `timezone` (valid IANA zone name such as `UTC` or `Asia/Shanghai`).

[`backend/config.example.toml`](../backend/config.example.toml) documents each key inline with its description, `[REQUIRED]`/`[OPTIONAL]` tag, `Env:`, `Default:`, constraints, and security warnings. Only the two JWT signing keys are uncommented required fields — placeholder values to replace — while every other key is commented out at its default.
