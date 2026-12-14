# RFC: Explicit inputs for the image build, one clock for the container

Status: implemented

English | [中文](2026-12-13-explicit-image-inputs-one-container-clock.zh.md)

Refines the mechanics of [the unified image](2026-06-06-single-multi-arch-image-with-caddy.md); its decision — one image, Caddy as the edge — stands.

## Problem

`docker/Dockerfile` compiled the backend, built the frontend, and assembled the runtime stage from inputs at three different levels of trust, none of them enforced:

- **The version string defaulted to a word that names a kind of build.** The binary's version (`-X main.version`, reported at `/api/v1/version` and compared by every deploy check) came from a `VERSION` build-arg whose default was `dev`. `dev` reads as a development image, so an image nobody named could pass for a real build at a glance. Two compose files built the image directly without passing a version, and those images reported it.
- **Fetched bits were unverified.** The s6-overlay tarballs arrived over `curl`/`ADD` and were untarred unchecked; Caddy's release binary arrived through a pipe into `tar`. Upstream publishes checksums for both; none was used. pnpm arrived through corepack, which Node stopped distributing from v25.
- **The image regenerated what the repository already committed.** `RUN go generate ./...` reran the generators inside the build, where the prek hook `backend-generate-check` already ran the same command at every commit and in CI, failing on any diff. The in-image run added no check: it silently repaired a drifted tree, so the image could ship output no commit ever saw. Once the metrics generator arrived under `backend/tools/` — a path `.dockerignore` keeps out of the context — that run failed the build outright (`stat /app/tools/metricsdoc: directory not found`).
- **The container carried a zone of its own.** `MARKPOST_TIMEZONE` set the container's OS zone through a symlink in the init hook; `[db].timezone` (the [DSN contract](../../../../specs/backend/dsn.md)) set the application clock: process `time.Local`, the Postgres session zone, GORM's `NowFunc`. Nothing connected the two; the quick-start compose never forwarded `MARKPOST_TIMEZONE`, and the ansible compose template passed neither, so no deployment path could set both halves to one non-UTC zone. The OS zone carried no correctness — every time column is `timestamptz`, and the frontend renders in the browser's zone — so its whole effect was the offset on Caddy's and s6's log timestamps. A third ambient source sat under both: a DSN that already carried `timezone=` turned `injectTimezone` into a no-op and bypassed the configured zone silently.

## Decision

### One word for an unnamed version

`ARG VERSION` defaults to `undefined` in `docker/Dockerfile` and `mcp/Dockerfile`, and every other path that cannot name a version says the same word: `effectiveVersion()`'s last resort in the backend, the `version` source default of the cli and of the MCP server, the MCP server's empty-config default, and the `build.yml` and `cli/Makefile` fallbacks. CI passes the git tag; the e2e suite builds `docker/Dockerfile` through dagger with no build arg, and the local-acceptance compose builds without `build.args` — both report `undefined`. `docker/build.py` never reaches the word: it resolves the version with `git describe --tags --always`, and a checkout that cannot be named fails the build ([MRFC 2026-12-13-clean-tree-version-strings](../simplification/2026-12-13-clean-tree-version-strings.md)). The VCS-revision fallback of a local build (`dev-<revision>`) stays: it names a commit. An image that cannot name its version says so in one word no reader can mistake for a release or a development build.

### Committed generated artifacts are the build's inputs

No generation command runs in the Dockerfile. Freshness has one home: the prek gate `backend-generate-check`, which fails a commit whose generated output drifted. The image compiles exactly the committed tree, and the committed `backend/docs/swagger.json` remains what API tooling imports.

### The build fetches nothing unverified

`# syntax=docker/dockerfile:1` enables the checksum flag at the top of the Dockerfile. The s6 noarch tarball sits behind `ADD --checksum=sha256:<literal>`; the arch tarball is fetched with `curl` and checked by `sha256sum -c` against a per-architecture literal. The literals are the sums upstream publishes for the release, and they live in the Dockerfile, so a version bump that skips them fails the build.

Caddy comes from its official image. A global `ARG CADDY_VERSION` names the tag, a `caddy` stage is `FROM caddy:${CADDY_VERSION}-alpine`, and the runtime stage copies `/usr/bin/caddy` out of that stage — the named stage because BuildKit does not expand variables in `COPY --from`. The image provides registry-digest integrity and per-platform resolution, and a bump is a tag edit.

pnpm is the one input that does not come from its official image; this is the proposal's amendment. The proposal pinned `ghcr.io/pnpm/pnpm` to the exact `packageManager` version, but that image publishes Alpine variants only from pnpm 12.15, and its `11.0.8` tag is a Debian-based standalone executable linked against glibc, which the `node:24-alpine3.21` build stage cannot run. What ships is the fallback the proposal named for an unusable tag: `npm install -g pnpm@<version>` in `docker/Dockerfile` and `devops/frontend.Dockerfile`, with the version read from the committed `frontend/package.json` during the build so the two cannot drift. corepack is in neither file.

### One zone, and the container has none of its own

`MARKPOST_TIMEZONE` is gone, and with it the init hook's `/etc/localtime` and `/etc/timezone` writes and the runtime image's `tzdata` package: the container's OS zone is UTC by construction — an inert default, not an input. The backend embeds the timezone database (`import _ "time/tzdata"` in `internal/infra/db.go`), so `time.LoadLocation` does not depend on the base image's `tzdata` package.

`[db].timezone` is the only zone in the system, and its contract is unchanged: the Postgres session zone, `time.Local`, and GORM's `NowFunc` follow it, and ansible renders `db_timezone` into `config.toml` and nowhere else. The README table and `.env.example` carry no `MARKPOST_TIMEZONE` row. Caddy's timestamps are the container's UTC — its console format prints no offset — while application logs stay in the configured zone. The startup `timezone resolved` line — process zone, configured zone, session zone — remains the drift check, and still catches the one configuration that can desync them: a DSN carrying its own `timezone=`.

### The init hook is gone with the knob

`docker/s6/cont-init.d/` does not exist. What was left of `01-setup.sh` once the clock was gone was `mkdir -p /app/data /app/data/logs`, which the image's `RUN mkdir -p /app/data`, ansible's `app_dirs`, the compose bind mounts, and timberjack's own `MkdirAll` already do. With the hook goes the race where a service could start before the clock symlink and the directories existed. `S6_KEEP_ENV=1` stays: it is what lets the two longruns read `MARKPOST_*` configuration. The delivery-attempt stats comments state that daily buckets are cut at the session time zone's midnight, which is what `DATE(created_at)` computes.

## Verification

[`TestVersionFrom`](../../../../backend/cmd/server/main_test.go) pins the backend's resolution order — the injected string, then the short VCS revision, then `undefined`. In `internal/infra`, `TestNew_PinsSessionTimezoneAndNowFunc` opens a pool on a non-UTC zone through the production path, and `TestNew_DailyBucketsFollowSessionTimezone` pins that a day is the session zone's calendar day.

On the built image — built from the repository root, with the root `.dockerignore` as its only context filter — `markpost version` and `/api/v1/version` both report `undefined` when no `VERSION` was passed, `apk info tzdata` finds no package, `/etc/cont-init.d` does not exist, and container start prints no init-script output. Started with `[db].timezone = "Asia/Shanghai"` — a zone the image carries no database for — the application boots, the `timezone resolved` line reads `CST` for the process zone and `Asia/Shanghai` for both the configured and the session zone, and every application log stamp carries `+08:00`. Caddy's console format stamps its lines in the container's UTC without printing an offset — `11:51:22` for a request served while the application's clock read `19:51`. The application creates `/app/data/logs` itself, with neither a bind mount nor an init hook.

Each failure path was built. A tampered noarch literal fails at `ADD --checksum` with `digest mismatch`; a tampered arch literal fails at `sha256sum -c` with `FAILED`; a version bumped to 3.2.1.0 with the literals untouched fails on the arch tarball; and a version naming no release fails on the arch tarball's `404`. On a cold builder the noarch `ADD` fails a missing release the same way: `digest mismatch` against the hash of the error page it fetched.

## Alternatives considered

**Make the version string a required input.** The go-build stage could test the variable before compiling and fail with the exact `--build-arg` invocation to rerun, and every caller would declare a string: CI the git tag, `docker/build.py` its resolved value, the e2e and local-acceptance compose files fixed values that name nothing either. The refusal buys no signal a word cannot carry — the deploy check already fails on any unnamed image — and it taxes every bare `docker build` run for a quick look.

**Keep `dev` as the default.** `dev` names a kind of build, so an image nobody named reads as a development image rather than as a missing input. `undefined` says what actually happened.

**Keep `go generate` in the image as insurance against a drifted tree.** It is not insurance: it never fails on drift, it repairs it, hiding exactly what the gate exists to expose. The gate is the honest mechanism; duplicating it without its assertion adds cost and subtracts signal.

**Caddy's static binary with release checksums and Sigstore verification.** Upstream documents the steps, but the pipeline then carries a download, a checksum step, and signature tooling to maintain; the official image provides the same integrity through registry digests with no fetch at all.

**Keep corepack, or install it back with `npm install -g corepack`.** Both keep the version coupling inside the Node image, and the second adds a global install to depend on a tool Node stopped distributing.

**Take pnpm from its official image.** The proposal's first choice, the way Caddy arrives. It loses at this repository's pinned version: `ghcr.io/pnpm/pnpm:11.0.8` is Debian-based and glibc-linked with no Alpine twin, so using it meant either moving the build stage and the dev frontend container to a Debian base, or copying the image's JavaScript bundle and running it on the stage's own Node — the first a base change for two images, the second a dependency on the image's internal layout. The version read from `package.json` keeps the single source the tag was meant to be.

**Bump pnpm to a release with an Alpine variant.** A dependency change outside this decision's reach, and it trades an install step for a dependency upgrade the frontend does not otherwise need.

**Link the two zones at the deployment layer.** One ansible variable (`db_timezone`) rendered into both `config.toml` and the compose environment, with the quick-start compose forwarding `MARKPOST_TIMEZONE`, makes the halves agree wherever ansible deploys. It removes nothing: both mechanisms stay, a third variable and a double render appear, and every path that does not go through ansible — e2e, local acceptance, a hand-written compose — still carries two unlinked knobs. It treats the disagreement, not the second source.

**Derive the edge's zone from the same configuration.** The init hook or the `caddy` run script could read `MARKPOST_DB__TIMEZONE`, or a CLI subcommand could print the resolved zone for `TZ`, so edge timestamps land in the configured zone too. The image would then carry a shell-to-configuration bridge whose only product is a local-looking offset on one log stream.

**Pin only the session zone and run the application in UTC.** Dropping the `time.Local` write would leave one ambient zone fewer still: `[db].timezone` would reach SQL day bucketing and nothing else, and every `time.Now()` caller, the log rotation schedule, and the API's offsets would be UTC. That changes what `internal/infra/db.go` pins, what the DSN contract promises, and what `db_test.go` asserts — a decision of its own, not an image-build one. This RFC takes the half that belongs to the image: the container has no zone.

**Drop the zone entirely: everything in UTC.** Deleting `[db].timezone` as well leaves one hard-coded zone, but it withdraws the local-clock option the DSN contract already promises deployments — daily buckets would cut at UTC midnight everywhere.

**Migrate the init hook to a native s6 oneshot.** Ordering edges — `go` and `caddy` depending on a `setup` oneshot — would close the startup race without touching what the script does. Once the clock knob is gone the script has nothing left to do, so the migration would preserve an init mechanism, one of them a compatibility layer, for a `mkdir` the image, the deployment, and the logger already perform.

## Consequences

What the decision bought: an image that cannot name its version says so; every s6 byte is checked against a literal the build fails without, and Caddy arrives by registry digest; the image compiles the committed tree and nothing else, and builds from the repository root without a step that reaches outside the context; and the system has one zone, with the container carrying none.

What it costs and leaves open:

- **pnpm is the one unchecked fetch.** It is installed at build time from the npm registry over TLS, with no literal of its own in the repository — the install this RFC wanted to remove, kept because the official image cannot serve this version on Alpine. Its version is exact by construction, since the build reads it from `package.json`.
- **`ADD --checksum` reports HTTP errors as digest mismatches.** It hashes whatever the URL returns, so a missing release or a transient 403 surfaces as `digest mismatch` naming the error page rather than as its own message. It also keys its cache on the literal: once the digest is in the builder cache the step makes no request, so a wrong noarch URL is caught by the arch tarball's fetch or by `tar`, while the bytes extracted stay exactly the ones the literal names.
- **Caddy is pinned by tag, not digest.** A bump is a tag edit; the tag itself stays upstream's to move.
- **The runtime image carries no zone database.** A future binary in the image that calls `time.LoadLocation` without embedding `time/tzdata` resolves nothing and falls back to UTC. The backend embeds it; the next binary to join the image must too.
- **A deployment on a non-UTC `[db].timezone` reads two clocks in one container**: application logs in the configured zone with their offset printed, Caddy's access lines in UTC with none. The cost is knowing which stream is being read when correlating the two.
- **Edge timestamps cannot be put in a deployment's local zone.** The knob that did it is deleted, and a quick-start `.env` that still sets `MARKPOST_TIMEZONE` carries an inert variable. The way back is deriving `TZ` from `[db].timezone` inside the container.
- **Switching `[db].timezone` to a non-UTC zone shifts application logs, the log rotation schedule, and the daily buckets at once**; logs spanning the switch show the boundary.
