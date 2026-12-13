# RFC: Explicit inputs for the image build, one clock for the container

Status: proposed

English | [中文](2026-12-13-explicit-image-inputs-one-container-clock.zh.md)

Refines the mechanics of [the unified image](../../implemented/process/2026-06-06-single-multi-arch-image-with-caddy.md); its decision — one image, Caddy as the edge — stands.

## Problem

`docker/Dockerfile` compiles the backend, builds the frontend, and assembles the runtime stage from inputs at three different levels of trust, none of them enforced:

- **The version string defaults instead of failing.** The binary's version (`-X main.version`, reported at `/api/v1/version` and compared by every deploy check) comes from a `VERSION` build-arg whose default is `dev`. Two compose files build the image directly without passing a version, so those images report a string that names nothing.
- **The build context is a blacklist.** `.dockerignore` names what to exclude; everything else rides into the builder. Nothing can prove the image was built from intended inputs only.
- **Fetched bits are unverified.** The s6-overlay tarballs arrive over `curl`/`ADD` and are untarred unchecked; Caddy's release binary arrives through a pipe into `tar`. Upstream publishes checksums for both; none is used. pnpm arrives through corepack, which Node stopped distributing from v25.
- **The image regenerates what the repository already committed.** `RUN go generate ./...` reruns the Swagger, embedded-CSS, and metrics generators inside the build. The prek hook `backend-generate-check` already runs the same command at every commit and in CI, failing on any diff — the in-image run adds no check; it silently repairs a drifted tree, so the image can ship output no commit ever saw.
- **Every binary carries an API spec releases cannot serve.** `backend/docs/docs.go` is swag-generated Go: it holds the whole OpenAPI spec as a string constant and registers it into swag's registry from `init()`. The blank import in `cmd/server/main.go` is what embeds it. Releases run with `debug = false`, which never registers the `/swagger` route — the spec is dead weight in the published binary.
- **Init is legacy and unordered.** Startup work lives in the v2-compatibility hook `cont-init.d/01-setup.sh` (apply `MARKPOST_TIMEZONE` to `/etc/localtime`; create the data directories). The `go` and `caddy` services are native s6 longruns with no dependency edge to that hook, so they can start before the clock symlink and the directories exist.
- **The clock has two unlinked knobs.** `MARKPOST_TIMEZONE` sets the container's OS zone — and therefore Caddy's log timestamps. `[db].timezone` (the [DSN contract](../../../../specs/backend/dsn.md)) sets the application clock: process `time.Local`, the Postgres session zone, GORM's `NowFunc`. Nothing connects the two; the quick-start compose never forwards `MARKPOST_TIMEZONE` at all, and the ansible compose template passes neither, so no deployment path can set both halves to one non-UTC zone.

## Proposal

- **The version string is a required input.** `ARG VERSION` loses its `dev` default in `docker/Dockerfile` and `mcp/Dockerfile`; the go-build stage tests the variable before compiling and fails with the exact `--build-arg` invocation to rerun. Every caller passes an explicit string: CI passes the git tag, `docker/build.py` passes its resolved string, the e2e and local-acceptance compose files pass fixed strings (`e2e`, `local`) declared in their `build.args`. An image that cannot name its version is not built.
- **The build context is an allowlist, asserted by a gate.** `.dockerignore` inverts: the root excludes everything, then re-includes `backend/`, `frontend/`, `mcp/`, and the `docker/` entries the build consumes — `Dockerfile`, `Caddyfile`, `s6/`, and the gate's own Dockerfile. The existing nested exclusions inside those trees (dev artifacts, local data, secret-shaped files) remain. A new `docker/context-check.Dockerfile` copies the filtered context and asserts: the root set is exactly the allowlist; `docker/` contains exactly its allowlist; no secret-shaped file (`.env*`, `*.pem`, `*.key`, `id_rsa*`, `id_ed25519*`) exists anywhere. A path-filtered CI job runs that build on every relevant change. A new build input therefore costs two deliberate edits — allowlist and gate — in the same change.
- **Committed generated artifacts are the build's inputs.** `go generate` leaves the Dockerfile. Freshness has one home: the prek gate that fails a commit whose generated output drifted. The image compiles exactly the committed tree. The committed `backend/docs/swagger.json` remains what API tooling imports; it does not need to be inside the binary to be authoritative.
- **Release binaries carry no embedded API spec.** The swagger route and its swaggo imports move behind a build-tag pair in `backend/cmd/server`. Without the tag, the binary imports the generated docs package and registers `/swagger` under `debug = true`. With `-tags noswagger`, the package is not imported and the route cannot exist at any debug setting. Docker Hub release builds pass `EMBED_SWAGGER=false` and compile with the tag; `docker/build.py` keeps the default, so local and dev-registry builds embed. One image shape per release: staging keeps validating the byte-identical artifact production runs. The CI compile step builds both variants so the tag pair cannot rot.
- **The build fetches nothing unverified.** `# syntax=docker/dockerfile:1` enables the checksum flag at the top of the Dockerfile. The s6 noarch tarball moves behind `ADD --checksum=sha256:<literal>`; the arch tarball keeps `curl` and gains a per-architecture literal checked by `sha256sum -c`. The literals live in the Dockerfile, so a version bump that skips them fails the build. Caddy comes from the official image — `COPY --from=caddy:<pinned>-alpine /usr/bin/caddy /usr/bin/caddy` — replacing the download with registry-digest integrity and per-platform resolution; a bump is a tag edit. pnpm comes from pnpm's official image the same way, with the tag pinned to the exact `packageManager` version; corepack leaves both `docker/Dockerfile` and `devops/frontend.Dockerfile`.
- **Init is a native s6 oneshot with explicit ordering.** `01-setup.sh` becomes `/etc/s6-overlay/scripts/setup`, run by an `s6-rc.d/setup` oneshot (`type: oneshot`, an `up` line invoking the script) that depends on `base`; `go` and `caddy` depend on `setup`. The edges are the whole guarantee: both services start only after `fix-attrs` and the setup script complete, and `cont-init.d/` is gone. `S6_KEEP_ENV=1` stays — it is what lets the setup script and the services read `MARKPOST_*` configuration.
- **One clock knob per deployment.** `db_timezone` (ansible's shared variable) renders into both halves: `[db].timezone` in `config.toml`, and `MARKPOST_TIMEZONE` in the compose environment. The quick-start compose forwards `MARKPOST_TIMEZONE`, making the knob the README documents effective. The backend embeds the timezone database (`import _ "time/tzdata"`), so `time.LoadLocation` no longer depends on the base image's `tzdata` package; the runtime image keeps `tzdata` installed for the `/etc/localtime` symlink. The startup `timezone resolved` line — process zone, configured zone, session zone — remains the drift check; after this change no deployment configuration can produce drift. A stale comment in the delivery-attempt stats (daily buckets follow the session zone, not UTC) is corrected in the same change.

## Alternatives considered

**Keep the `dev` default and rely on callers.** CI and `docker/build.py` already pass the string; the default only serves builds that forget, and an image whose version names nothing fails at deploy verification — the most expensive place to learn it. A build-time refusal costs one rerun with the flag.

**A denylist plus tests, or `COPY --exclude` per instruction.** A denylist proves only that named files are excluded; anything it misses passes silently. `COPY --exclude` narrows the same idea to one instruction at a time — every future COPY and every other Dockerfile over the context would restate it. Exclusion-by-default inverts the proof: whatever is in the context is there because the allowlist said so, and the gate turns that into a checkable assertion.

**Keep `go generate` in the image as insurance against a drifted tree.** It is not insurance: it never fails on drift, it repairs it, hiding exactly what the gate exists to expose. The gate is the honest mechanism; duplicating it without its assertion adds cost and subtracts signal.

**Two image variants per release so staging keeps the spec.** Staging's job is to validate the byte-identical artifact production runs; a variant line breaks that guarantee, doubles the publish matrix, and buys a UI staging's own `debug = false` already does not serve. API exploration keeps working from the committed `swagger.json`.

**`npm install -g corepack` or `npm install -g pnpm`.** Both keep the version coupling inside the Node image and add a global install step to every build. The official pnpm image pins the exact version as a tag, ships pnpm's documented Docker recipe, and installs nothing at build time.

**Caddy's static binary with release checksums and Sigstore verification.** Upstream documents the steps, but the pipeline then carries a download, a checksum step, and signature tooling to maintain; the official image provides the same integrity through registry digests with no fetch at all.

**Add `dependencies.d/base` to the services, keep the legacy hook.** The markers alone fix the ordering race without touching the init style — but two init mechanisms, one of them a compatibility layer, remain in the image for one script's worth of work. The native oneshot costs the same edges and removes the layer.

**All-UTC: delete `MARKPOST_TIMEZONE`.** One hard-coded zone is simpler still, but it withdraws the local-clock option the `[db].timezone` contract already promises deployments, and log timestamps stop matching the operator's wall clock. One linked knob keeps the promise at one variable per deployment.

## Acceptance criteria

- A `docker build` without `VERSION` fails in the go-build stage with a message naming the build-arg; every caller — CI, `docker/build.py`, the e2e compose, the acceptance compose — builds with an explicit string.
- The context gate passes on the merged tree; a stray file at the root or a secret-shaped file anywhere in the context fails it.
- No generation command runs during the image build.
- The release build answers 404 on `/swagger/*` even with `MARKPOST_DEBUG=true`; the dev-registry build serves the UI under `debug = true`; `backend/docs/swagger.json` is identical in both.
- A mismatched checksum literal or s6 release URL fails the image build.
- With `MARKPOST_TIMEZONE=Asia/Shanghai`: the startup log shows the setup oneshot completing before `go` and `caddy` start; `/etc/localtime` resolves to Asia/Shanghai; Caddy log stamps carry +08:00; the `timezone resolved` line reports one zone across process, config, and session.
- An ansible deployment renders one `db_timezone` value into both `config.toml` and the compose environment.

## Risks

- Every new build input — for example the `docker/caddy/core` file the [Caddyfile routing-core proposal](2026-12-13-caddyfile-core-and-config-drift-gates.md) bakes into the image — now costs a deliberate allowlist and gate edit in the same change. That friction is the design: the gate's failure is the mechanism working.
- `ADD --checksum` validates the bytes after GitHub's release redirect and reports HTTP errors as digest mismatches, so a transient 403 surfaces as a checksum failure rather than its own message.
- The pnpm image tag must exist for the exact `packageManager` version; if upstream stops publishing it, the fallback is an explicit `npm install -g pnpm@<version>` step, reintroducing the install this decision removes.
- The `noswagger` variant is a second compile shape: CI compiles it, but unit tests and the linter run the default variant, so a tag-pair break surfaces at compile time, not in tests.
- Release images permanently carry no embedded spec; serving the UI again requires rebuilding with the default embed setting — the reintroduction condition, recorded here.
- A deployment switching its knob to a non-UTC zone shifts both log pipelines at once; logs spanning the switch show the boundary.
- The CI workflow changes (a context-gate job, the `EMBED_SWAGGER` build-arg) are ask-first surfaces; this RFC is the ask.
