# Docker images

English | [中文](docker.zh.md)

Two images ship from this repository: the production markpost image from `docker/Dockerfile` — Go backend, static frontend, Caddy, and s6-overlay in one container — and the standalone `markpost-mcp` image from `mcp/Dockerfile` ([mcp-server.md](mcp-server.md)). This page owns the image build; deployment procedures are in [deployment.md](deployment.md), and the single-image rationale in [its decision record](../.agents/rfcs/implemented/process/2026-06-06-single-multi-arch-image-with-caddy.md).

## Base images

| Image                | Stage               | Role                                                               |
| -------------------- | ------------------- | ------------------------------------------------------------------ |
| `golang:1.26-alpine` | Go builder          | compiles the static backend binary                                 |
| `node:24-alpine3.21` | frontend builder    | runs `pnpm build`                                                  |
| `caddy:2.9.1-alpine` | Caddy binary source | `/usr/bin/caddy` comes from it; tag via global `ARG CADDY_VERSION` |
| `alpine:3.21`        | runtime             | the final image, and the `markpost-mcp` runtime                    |

Every base image is pinned to a specific Alpine version; no `latest` tag is used.

## Image layout and runtime

- `go-build` downloads modules from `backend/go.mod` and `backend/go.sum`, copies `backend/`, and builds with `CGO_ENABLED=0` and `-ldflags "-w -s -X main.version=${VERSION}"`; it compiles the committed tree, and the `backend-generate-check` prek gate fails a commit whose generated output drifted.
- `node-build` installs dependencies from the frontend manifest, lockfile, and workspace with `pnpm install --frozen-lockfile`, copies `frontend/`, and runs `pnpm build`, emitting the static `out/` directory.
- The runtime stage is `alpine:3.21` with `ca-certificates` and `curl` — no `tzdata`: the OS zone is UTC and the binary embeds its timezone database for `[db].timezone`. It carries s6-overlay, Caddy, the routing core at `/etc/caddy/core`, the `Caddyfile` wrapper, the backend binary with `templates/` and `locales/`, and `out/` at `/app/frontend`; workdir `/app`, `ENTRYPOINT ["/init"]`.
- s6 services: the `user` bundle enables `go` and `caddy`, `caddy` depends on `go`, `go` runs `markpost`, `caddy` runs `caddy run --config /etc/caddy/Caddyfile`; both are `longrun`.
- Routing core: `docker/caddy/core` holds every routing definition environments share and is baked into the image; Caddyfiles are wrappers that `import core`. Only container-internal addresses (backend `127.0.0.1:7330`, static files under `/app/frontend`) live there; global options, site address, and TLS stay in the wrapper. `docker/Caddyfile` is the plain-HTTP default; `docker/Caddyfile.local` adds `tls internal` for acceptance and e2e.
- pnpm is installed with `npm install -g pnpm@<version>`, the version read from `package.json`'s `packageManager` field in both `docker/Dockerfile` and `devops/frontend.Dockerfile`, so they cannot drift; corepack is not used (Node dropped it in v25) and pnpm's official image has no Alpine variant for the pinned version.
- `mcp/Dockerfile` builds `markpost-mcp` from `mcp/` on `golang:1.26-alpine`, then an `alpine:3.21` runtime with `ca-certificates`, `tzdata`, a non-root `markpost` user, `MARKPOST_MCP_HTTP_ADDR=0.0.0.0:8973`, entrypoint `markpost-mcp`, default command `http`.

## Verified inputs

- s6-overlay tarballs are checked before use: noarch through `ADD --checksum`, per-architecture through `sha256sum -c`, each against a sha256 literal in `docker/Dockerfile`; a bump that skips the literals fails the build.
- Caddy's binary is copied from its official image, pinned by tag via the global `ARG`.
- `VERSION` is a build-arg baked into both binaries via `-X main.version`; bare `docker build` leaves it `undefined`, and the deploy pipeline passes the git tag or `git describe` output.
- pnpm is the one input without a literal, derived from `package.json`.

## Build context and cache

- Every build surface — `docker/build.py`, the `devops/` compose files, and `.github/workflows/docker-publish.yml` — builds from the repository root, so the root `.dockerignore` is the only context filter; there are no subtree dockerignores.
- In `.dockerignore`, no-slash patterns (`.env`, `*.log`) match the context root only, unlike gitignore, so nested artifacts, secrets, and local variants need explicit `**/` patterns (`**/.env*`, key material, `**/*.local*`, artifact directories); a build needing a matching in-tree file must add a `!` exception in the same change.
- Dependencies come before source so code changes never invalidate the dependency layer: module files with `go mod download` before `backend/`, and `frontend/package.json` with its lockfile and workspace before `frontend/`.
- Registry-based cache (`--cache-to` / `--cache-from`) is not used by `docker/build.py`: the internal registry gains nothing from cross-machine layers and `mode=max` blobs would consume disk. Only the local cache applies (`--no-cache` disables it); the release workflow uses GitHub Actions cache (`type=gha`).

## Build tool and docker/build.py

- `docker/build.py` is the local build entry point: environment checks, `docker build` for the host's platform, then with `--push` a `docker push` per tag. It never modifies the environment; a failed check exits with instructions. Its flags, default registry and `main` tag, and exit codes (`0` success, `1` build or push failure, `2` environment check or bad arguments) live in the script.
- Checks before any build: `docker info` succeeds, `git describe --tags --always` resolves the version, and `git status --porcelain=v1 --untracked-files=all` is empty; a dirty tree's refusal lists the files in the way.
- Version contract: `git describe --tags --always` at the repository root is the whole shared contract between `docker/build.py` and the deploy playbook's dev version check — no shared script exists. It yields the tag name on a tag, `<tag>-<count>-g<hash>` after one, or the abbreviated hash with no tags, so pre-release builds carry distinct identities. A non-repository or zero-commit checkout fails with `git describe`'s own error; no fallback exists, and a build passing no `VERSION` reports `undefined`.
- Multi-architecture images come only from `.github/workflows/docker-publish.yml`: native amd64 and arm64 builds (no QEMU), per-arch tags, then manifest lists merging both platforms. Docker tags drop the leading `v`; `latest` moves only for exactly `vX.Y.Z`. The workflow builds both `docker/Dockerfile` and `mcp/Dockerfile`, passing the git tag as `VERSION`; the rolling `main` tag lives on the internal registry only, pushed by `docker/build.py`.
- The contracts are decided in [the clean-tree version record](../.agents/rfcs/implemented/simplification/2026-12-13-clean-tree-version-strings.md), [the verified-inputs record](../.agents/rfcs/implemented/process/2026-12-13-explicit-image-inputs-one-container-clock.md), and [the routing-core record](../.agents/rfcs/implemented/process/2026-12-13-caddyfile-core-and-config-drift-gates.md).

## docker/ directory layout

- `docker/Dockerfile` — production multi-stage image; `docker/build.py` — local build script.
- `docker/caddy/core` — shared routing core; `docker/Caddyfile` and `docker/Caddyfile.local` — its wrappers.
- `docker/s6/s6-rc.d/` — s6 service definitions (`go`, `caddy`, `user` bundle).
- `docker/docker-compose.yml` — quick start (published image, Postgres, migrate one-shot); `docker/.env.example` — its env template.
- `docker/docker-compose.local.yml` — acceptance compose (production topology, local source build, internal TLS); `docker/config.local.toml` — its config.
- `mcp/Dockerfile` — standalone `markpost-mcp` image; `devops/frontend.Dockerfile` and `devops/backend.Dockerfile` — dev images with hot reload.
