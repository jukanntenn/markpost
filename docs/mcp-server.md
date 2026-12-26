# markpost-mcp server

English | [中文](mcp-server.zh.md)

`markpost-mcp` exposes a running markpost instance to AI agents over the Model Context Protocol. It is an independent Go module at `mcp/` (`github.com/jukanntenn/markpost/mcp`) that talks to an instance only through its public contract — the `/api/v1` REST API plus the two public post endpoints — and imports nothing from the backend, allowing independent build, release, and one binary pointed at any instance. The architecture mirrors [github/github-mcp-server](https://github.com/github/github-mcp-server): a thin typed REST client wrapped by MCP tool handlers that return the backend's JSON verbatim. The MCP layer uses the official [`modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk) v1.7.0; tools are typed handlers whose JSON Schema the SDK derives from the argument structs. Install and configuration: [mcp.md](mcp.md); rationale: [the decision record](../.agents/rfcs/implemented/feature/2026-09-03-mcp-server.md).

## Toolsets

- Four toolsets mirror the REST surface: `posts`, `delivery`, and `account` are on by default; `admin` is opt-in because most credentials are not admin and its tools are the most destructive. Forty-seven tools in total; the full catalog (names, descriptions, annotations, schemas) is the snapshot at `mcp/internal/tools/testdata/tools.json`.
- Naming is `verb_noun`; admin tools carry an `admin_` prefix matching REST `/admin`.
- `--toolsets` (or `MARKPOST_MCP_TOOLSETS`) selects the enabled sets; `all` expands to every toolset. Registration validates every requested name before registering anything, so a typo fails at startup with no partial server.
- `--read-only` (or `MARKPOST_MCP_READ_ONLY`) removes every write tool at registration time — a server-side guarantee, not a client-side promise. Read tools carry `ReadOnlyHint: true`; destructive tools carry `DestructiveHint: true`.
- `create_post` resolves the caller's post key through the authenticated `GET /api/v1/post-key`, submits `{title, body}` to the public `POST /{post_key}` endpoint, and returns `{id, url}` with the URL composed from the base URL. `get_post` fetches `GET /{qid}?format=raw`, returning the Markdown source rather than rendered HTML.
- Tool output is the backend's REST JSON verbatim, indented, as text content; tool errors carry the backend's error code and message plus the HTTP status, so agents see markpost's semantics, not a client-side paraphrase.

## Authentication

- markpost has no personal access tokens and access tokens expire after 24 hours by default, so the server authenticates with username/password from the environment — `MARKPOST_MCP_USERNAME` and `MARKPOST_MCP_PASSWORD`, environment-only by design (never flags) to keep credentials out of shell history.
- It logs in eagerly at startup so a bad URL or credential fails fast, and stores each new token pair from markpost's refresh-token rotation.
- A 401 triggers one recovery pass under the client mutex: refresh with the current refresh token, then re-login if that is rejected; comparing the failed access token prevents concurrent refreshes, which would trip the backend's token-theft reuse detection.
- `change_my_password` adopts the fresh token pair the backend returns, so the MCP session survives its own password change.
- Users created through GitHub OAuth without a local password cannot authenticate.

## Transports and configuration

- `stdio` serves local MCP hosts over stdin/stdout and logs only to stderr.
- `http` serves the streamable-http transport in stateless mode at `127.0.0.1:8973/mcp` by default. A configured `--http-token` is enforced by a constant-time bearer check; with no token the listener stays on loopback, and exposing it is the publisher's choice. A static bearer is the v1 protection — there is no MCP-native OAuth.
- The CLI is `urfave/cli/v2` with two subcommands; urfave v2 does not propagate app-level flags, so each subcommand repeats its flags and binds them to the `MARKPOST_MCP_*` environment.

| Flag                  | Environment               | Default                  | Meaning                                      |
| --------------------- | ------------------------- | ------------------------ | -------------------------------------------- |
| `--url`               | `MARKPOST_MCP_URL`        | — (required)             | instance base URL                            |
| `--toolsets`          | `MARKPOST_MCP_TOOLSETS`   | `posts,delivery,account` | enabled toolsets (comma-separated, or `all`) |
| `--read-only`         | `MARKPOST_MCP_READ_ONLY`  | false                    | drop every write tool                        |
| `--addr` (http)       | `MARKPOST_MCP_HTTP_ADDR`  | `127.0.0.1:8973`         | HTTP listen address                          |
| `--path` (http)       | `MARKPOST_MCP_HTTP_PATH`  | `/mcp`                   | HTTP endpoint path                           |
| `--http-token` (http) | `MARKPOST_MCP_HTTP_TOKEN` | —                        | bearer token clients must present            |

## Testing

Three layers:

- Unit — the REST client is contract-tested against an `httptest` fake that records requests (login, refresh, retry, query building, error mapping); every tool runs through an in-memory MCP session on success and error paths.
- Tool snapshot — `mcp/internal/tools/testdata/tools.json` locks the tool surface; any change is a deliberate, reviewed diff, regenerated with `go test ./internal/tools -run TestToolSnapshot -update`.
- E2E — `mcp/e2e` behind the `--tags e2e` build flag: starts a PostgreSQL testcontainer, builds and runs the real backend with migrations and a seeded admin, launches the real binary over stdio, and drives every toolset through an SDK client.

## Distribution

Release tags attach cross-compiled binaries (linux and darwin on amd64 and arm64, windows on amd64, CGO disabled) to the GitHub release and publish the standalone multi-arch `jukanntenn/markpost-mcp` Docker image built from `mcp/Dockerfile`, which serves `http`. `go install github.com/jukanntenn/markpost/mcp/cmd/markpost-mcp@latest` installs from source; the release workflow builds both images ([docker.md](docker.md)).
