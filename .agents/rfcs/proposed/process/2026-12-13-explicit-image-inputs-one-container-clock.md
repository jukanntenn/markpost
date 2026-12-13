# RFC: Explicit inputs for the image build, one clock for the container

Status: proposed

English | [中文](2026-12-13-explicit-image-inputs-one-container-clock.zh.md)

Refines the mechanics of [the unified image](../../implemented/process/2026-06-06-single-multi-arch-image-with-caddy.md); its decision — one image, Caddy as the edge — stands.

## Problem

`docker/Dockerfile` compiles the backend, builds the frontend, and assembles the runtime stage from inputs at three different levels of trust, none of them enforced:

- **The version string defaults to a word that names a kind of build.** The binary's version (`-X main.version`, reported at `/api/v1/version` and compared by every deploy check) comes from a `VERSION` build-arg whose default is `dev`. `dev` reads as a development image, so an image nobody named can pass for a real build at a glance. Two compose files build the image directly without passing a version, and those images report it.
- **Fetched bits are unverified.** The s6-overlay tarballs arrive over `curl`/`ADD` and are untarred unchecked; Caddy's release binary arrives through a pipe into `tar`. Upstream publishes checksums for both; none is used. pnpm arrives through corepack, which Node stopped distributing from v25.
- **The image regenerates what the repository already committed.** `RUN go generate ./...` reruns the Swagger, embedded-CSS, and metrics generators inside the build. The prek hook `backend-generate-check` already runs the same command at every commit and in CI, failing on any diff — the in-image run adds no check; it silently repairs a drifted tree, so the image can ship output no commit ever saw.
- **The container carries a zone of its own.** `MARKPOST_TIMEZONE` sets the container's OS zone through a symlink in the init hook; `[db].timezone` (the [DSN contract](../../../../specs/backend/dsn.md)) sets the application clock: process `time.Local`, the Postgres session zone, GORM's `NowFunc`. Nothing connects the two; the quick-start compose never forwards `MARKPOST_TIMEZONE` at all, and the ansible compose template passes neither, so no deployment path can set both halves to one non-UTC zone. The OS zone carries no correctness — every time column is `timestamptz`, and the frontend renders in the browser's zone — so its whole effect is the offset on Caddy's and s6's log timestamps. A third ambient source sits under both: a DSN that already carries `timezone=` turns `injectTimezone` into a no-op and bypasses the configured zone silently.

## Proposal

- **The version string says `undefined` when nobody supplied one.** `ARG VERSION` defaults to `undefined` in `docker/Dockerfile` and `mcp/Dockerfile`, and every other path that cannot name a version says the same word: `effectiveVersion()`'s last resort, `scripts/build_version.py`'s fallback for a repository without commits, and the `build.yml` fallback. A build still never refuses and no caller changes — CI passes the git tag, `docker/build.py` passes its resolved string, and the e2e and local-acceptance compose files keep building without `build.args` and report `undefined`. The VCS-revision fallback of a local build (`dev-<revision>`) stays: it names a commit. An image that cannot name its version says so in one word no reader can mistake for a release or a development build.
- **Committed generated artifacts are the build's inputs.** `go generate` leaves the Dockerfile. Freshness has one home: the prek gate that fails a commit whose generated output drifted. The image compiles exactly the committed tree. The committed `backend/docs/swagger.json` remains what API tooling imports.
- **The build fetches nothing unverified.** `# syntax=docker/dockerfile:1` enables the checksum flag at the top of the Dockerfile. The s6 noarch tarball moves behind `ADD --checksum=sha256:<literal>`; the arch tarball keeps `curl` and gains a per-architecture literal checked by `sha256sum -c`. The literals live in the Dockerfile, so a version bump that skips them fails the build. Caddy comes from the official image — `COPY --from=caddy:<pinned>-alpine /usr/bin/caddy /usr/bin/caddy` — replacing the download with registry-digest integrity and per-platform resolution; a bump is a tag edit. pnpm comes from pnpm's official image the same way, with the tag pinned to the exact `packageManager` version; corepack leaves both `docker/Dockerfile` and `devops/frontend.Dockerfile`.
- **One zone, and the container has none of its own.** `MARKPOST_TIMEZONE` is deleted, and with it the init hook's `/etc/localtime` and `/etc/timezone` writes and the runtime image's `tzdata` package: the container's OS zone is UTC by construction — an inert default, not an input. The backend embeds the timezone database (`import _ "time/tzdata"`), so `time.LoadLocation` no longer depends on the base image's `tzdata` package. `[db].timezone` is the only zone in the system, and its contract is unchanged: the Postgres session zone, `time.Local`, and GORM's `NowFunc` still follow it, and ansible still renders `db_timezone` into `config.toml` and nowhere else. The quick-start compose, the README table, and `.env.example` lose the `MARKPOST_TIMEZONE` row. Caddy's and s6's timestamps are UTC with explicit offsets; application logs stay in the configured zone. The startup `timezone resolved` line — process zone, configured zone, session zone — remains the drift check, and still catches the one configuration that can desync them: a DSN carrying its own `timezone=`.
- **The init hook goes with the knob.** What is left of `cont-init.d/01-setup.sh` once the clock is gone is `mkdir -p /app/data /app/data/logs`, which the image's `RUN mkdir -p /app/data`, ansible's `app_dirs`, the compose bind mounts, and timberjack's own `MkdirAll` already do. `docker/s6/cont-init.d/` disappears, and with it the race where a service could start before the clock symlink and the directories existed. `S6_KEEP_ENV=1` stays — it is what lets the two longruns read `MARKPOST_*` configuration. A stale comment in the delivery-attempt stats (daily buckets follow the session zone, not UTC) is corrected in the same change.

## Alternatives considered

**Make the version string a required input.** The go-build stage could test the variable before compiling and fail with the exact `--build-arg` invocation to rerun, and every caller would declare a string: CI the git tag, `docker/build.py` its resolved value, the e2e and local-acceptance compose files fixed values that name nothing either. The refusal buys no signal a word cannot carry — the deploy check already fails on any unnamed image — and it taxes every bare `docker build` run for a quick look.

**Keep `dev` as the default.** `dev` names a kind of build, so an image nobody named reads as a development image rather than as a missing input. `undefined` says what actually happened.

**Keep `go generate` in the image as insurance against a drifted tree.** It is not insurance: it never fails on drift, it repairs it, hiding exactly what the gate exists to expose. The gate is the honest mechanism; duplicating it without its assertion adds cost and subtracts signal.

**`npm install -g corepack` or `npm install -g pnpm`.** Both keep the version coupling inside the Node image and add a global install step to every build. The official pnpm image pins the exact version as a tag, ships pnpm's documented Docker recipe, and installs nothing at build time.

**Caddy's static binary with release checksums and Sigstore verification.** Upstream documents the steps, but the pipeline then carries a download, a checksum step, and signature tooling to maintain; the official image provides the same integrity through registry digests with no fetch at all.

**Link the two zones at the deployment layer.** One ansible variable (`db_timezone`) rendered into both `config.toml` and the compose environment, with the quick-start compose forwarding `MARKPOST_TIMEZONE`, makes the halves agree wherever ansible deploys. It removes nothing: both mechanisms stay, a third variable and a double render appear, and every path that does not go through ansible — e2e, local acceptance, a hand-written compose — still carries two unlinked knobs. It treats the disagreement, not the second source.

**Derive the edge's zone from the same configuration.** The init hook or the `caddy` run script could read `MARKPOST_DB__TIMEZONE`, or a CLI subcommand could print the resolved zone for `TZ`, so edge timestamps land in the configured zone too. The image would then carry a shell-to-configuration bridge whose only product is a local-looking offset on one log stream.

**Pin only the session zone and run the application in UTC.** Dropping the `time.Local` write would leave one ambient zone fewer still: `[db].timezone` would reach SQL day bucketing and nothing else, and every `time.Now()` caller, the log rotation schedule, and the API's offsets would be UTC. That changes what `internal/infra/db.go` pins, what the DSN contract promises, and what `db_test.go` asserts — a decision of its own, not an image-build one. This RFC takes the half that belongs to the image: the container has no zone.

**Drop the zone entirely: everything in UTC.** Deleting `[db].timezone` as well leaves one hard-coded zone, but it withdraws the local-clock option the DSN contract already promises deployments — daily buckets would cut at UTC midnight everywhere.

**Migrate the init hook to a native s6 oneshot.** Ordering edges — `go` and `caddy` depending on a `setup` oneshot — would close the startup race without touching what the script does. Once the clock knob is gone the script has nothing left to do, so the migration would preserve an init mechanism, one of them a compatibility layer, for a `mkdir` the image, the deployment, and the logger already perform.

## Acceptance criteria

- An image built without `VERSION` reports `undefined` at `/api/v1/version`; CI and `docker/build.py` builds report their resolved strings; a repository without commits bakes `undefined`; no caller gained a `--build-arg`.
- No generation command runs during the image build.
- A mismatched checksum literal or s6 release URL fails the image build.
- With `[db].timezone = Asia/Shanghai`: the `timezone resolved` line reports one zone across process, config, and session; application log stamps carry +08:00; Caddy log stamps carry +00:00.
- The image ships no `tzdata` package and no `docker/s6/cont-init.d/`; no init script output appears at container start.
- An ansible deployment renders `db_timezone` into `config.toml` and passes no timezone variable to the container; the quick-start compose, the README table, and `.env.example` no longer mention `MARKPOST_TIMEZONE`.

## Risks

- `ADD --checksum` validates the bytes after GitHub's release redirect and reports HTTP errors as digest mismatches, so a transient 403 surfaces as a checksum failure rather than its own message.
- The pnpm image tag must exist for the exact `packageManager` version; if upstream stops publishing it, the fallback is an explicit `npm install -g pnpm@<version>` step, reintroducing the install this decision removes.
- The runtime image carries no zone database: a future binary in the image that calls `time.LoadLocation` without embedding `time/tzdata` resolves nothing and falls back to UTC. The backend embeds it; the next binary to join the image must too.
- A deployment running a non-UTC `[db].timezone` reads two offsets in one container — application logs in the configured zone, Caddy access logs in UTC. Both are explicit and comparable; the cost is a conversion when correlating the two streams.
- Edge timestamps can no longer be put in a deployment's local zone: the knob that did it is deleted, and a quick-start `.env` that still sets `MARKPOST_TIMEZONE` carries an inert variable. The way back is deriving `TZ` from `[db].timezone` inside the container.
- A deployment switching `[db].timezone` to a non-UTC zone shifts application logs, the log rotation schedule, and the daily buckets at once; logs spanning the switch show the boundary.
- The image changes and the one-line `build.yml` fallback are ask-first surfaces (Docker images, CI workflows); this RFC is the ask.
