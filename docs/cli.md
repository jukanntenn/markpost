# markpost CLI

English | [中文](cli.zh.md)

`markpost` is the standalone client for one markpost server per config file: sessions, publishing, and an API passthrough for humans and AI agents. It is its own Go module in `cli/` (`markpost/cli`), never importing the backend; usage in [`cli/README.md`](../cli/README.md), rationale in [the decision record](../.agents/rfcs/implemented/feature/2026-09-03-standalone-agent-cli.md).

## Scope and stack

- Framework: `urfave/cli/v2` (the backend's); flags precede positional arguments.
- gh-style layout: lazy `Factory` (`internal/cliapp`), injectable `IOStreams` (`internal/iostreams`), typed REST client (`internal/api`) with 401 → refresh → retry-once; wire types mirror server DTOs by hand, and `Main` in `internal/cmd` owns error printing and exit codes.

## Commands

| Command                    | Purpose                                                                                 | Auth                 |
| -------------------------- | --------------------------------------------------------------------------------------- | -------------------- |
| `auth login`               | password (flags, prompts, `--password-stdin`) or `--token`; stores session              | —                    |
| `auth status`              | session, expiry; verifies via `/api/v1/me/retention`                                    | optional             |
| `auth token`               | prints the token                                                                        | session              |
| `auth logout`              | best-effort revoke, clears local credentials, keeps server                              | session              |
| `posts create`             | markdown (`--file <path \| ->`, args, stdin); prints URL; `--json` → `{qid, url}`       | post key or session  |
| `posts list`               | table or `--json`; `--search` / `--page` / `--limit`                                    | session              |
| `posts view <qid>`         | `--format raw` (default), `html`, `url`                                                 | — (public route)     |
| `posts delete <qid>`       | `--yes` when non-interactive; prompts on TTY                                            | session              |
| `post-key show` / `rotate` | prints the key; rotate invalidates it immediately                                       | session              |
| `api <endpoint>`           | relative under `/api/v1`, absolute verbatim; `-X`, `--input <file \| ->`; body verbatim | session when present |
| `status`                   | health, readiness, version; `--json`                                                    | —                    |
| `config get/set`           | local key: `server`                                                                     | —                    |
| `version`                  | CLI version                                                                             | —                    |

## Session and configuration

- `config.toml` resolves `$MARKPOST_CONFIG_DIR` > `$XDG_CONFIG_HOME/markpost` > `~/.config/markpost`; atomic 0600 in a 0700 dir, it holds server, identity, tokens, expiry.
- Environment: `MARKPOST_SERVER` (also the `--server` flag's env), `MARKPOST_TOKEN` (no refresh; a 401 is terminal), `MARKPOST_POST_KEY`.
- Precedence: `--server` > `MARKPOST_SERVER` > stored; `MARKPOST_TOKEN` > stored token; a stored session serves only its own server.
- A 401 with a stored refresh token refreshes once, persists the pair, and retries; `auth login --token` verifies before storing.

## Output and exit codes

- Results on stdout; diagnostics and prompts on stderr. `--json` is compact piped, indented on a TTY; prompts need both streams to be terminals — non-interactive callers get flag errors.
- Exit codes follow gh: `0` success, `1` failure, `2` canceled, `4` auth (login hint printed).
- Agent detection (`internal/agentenv`, gh's env conventions, `AI_AGENT` first) turns usage errors into full app help and adds `Agent/<name>` to the User-Agent.

## Testing

- Unit (`go test ./...`): exact-output assertions against the httptest fake in `internal/testserver`; command tests run in-process.
- Acceptance (`go test -tags acceptance ./acceptance`): execs the built binary against a real server (needs `MARKPOST_E2E_BASE_URL`, `MARKPOST_E2E_USERNAME`, `MARKPOST_E2E_PASSWORD`; skips otherwise); it sleeps because a same-second logout and re-login blacklists the reissued token.
