# Docker Build Specification

English | [中文](build-specification.zh.md)

## Base Images

| Image                | Stage               | Version               | Size (compressed) |
| -------------------- | ------------------- | --------------------- | ----------------- |
| `golang:1.26-alpine` | Backend builder     | Pinned to Alpine      | ~150MB            |
| `alpine:3.21`        | Backend runtime     | Pinned                | ~3MB              |
| `node:24-alpine3.21` | Frontend builder    | Pinned to Alpine 3.21 | ~60MB             |
| `caddy:2.9.1-alpine` | Caddy binary source | Pinned to Alpine      | ~18MB             |

All base images are pinned to specific Alpine versions (`alpine:3.21`, `alpine3.21`) for build reproducibility. Unpinned `latest` tags are not used.

## Build Tool

**docker build** — the Docker CLI's own build command, for the build host's platform.

Key features used:

- Single-platform builds (every build host and every server runs amd64)
- Local build cache (registry-based cache is deliberately unused — see Build Cache below)
- Multi-stage Dockerfile builds

Multi-architecture images come from the release workflow alone (`.github/workflows/docker-publish.yml`), which does not use `docker/build.py`. See the [`docker build` documentation](https://docs.docker.com/reference/cli/docker/image/build/) for reference.

## Directory Structure

```
markpost/
├── .dockerignore                    # The only dockerignore — every build uses the repo root as context
├── docker/                          # Production image building
│   ├── build.py                     # Build script (environment check + docker build + docker push per tag)
│   ├── Dockerfile                   # Single multi-stage production image (backend + frontend + s6 runtime)
│   ├── caddy/core                   # Routing core baked at /etc/caddy/core; the Caddyfiles are wrappers importing it
│   ├── Caddyfile / Caddyfile.local  # Caddy wrappers importing the baked core
│   ├── docker-compose.yml           # Docker Compose quick start (user-facing)
│   ├── docker-compose.local.yml     # Acceptance compose (production topology, local source)
│   └── s6/                          # s6-overlay service definitions (Caddy + Go backend)
├── devops/                          # Development environment
│   ├── dev.py                       # Dev environment manager (all services in Docker)
│   ├── docker-compose.yml           # Dev services (backend, frontend, postgres)
│   ├── backend.Dockerfile           # Backend dev image (with hot-reload)
│   ├── frontend.Dockerfile          # Frontend dev image
│   └── ansible/                     # Deployment playbooks and templates
├── backend/                         # No subtree dockerignore — root **/ patterns cover nested paths
└── frontend/
    └── package.json                 # Pins the pnpm version in "packageManager"
```

## Optimization Mechanisms

### Layer Cache Ordering

Dependencies are installed before source code is copied. This ensures that code changes don't invalidate the expensive dependency installation layer.

**Backend** (`go-build` stage of `docker/Dockerfile`):

1. `COPY go.mod go.sum` → `RUN go mod download` — cached unless dependencies change
2. `COPY . .` → `RUN CGO_ENABLED=0 go build` — only re-runs after source changes

The image compiles the committed tree: no generation command runs in the build, and the prek gate `backend-generate-check` is what fails a commit whose generated output drifted.

**Frontend** (`node-build` stage):

1. `COPY package.json pnpm-lock.yaml pnpm-workspace.yaml` → `RUN pnpm install --frozen-lockfile` — cached unless dependencies change
2. `COPY . .` — invalidated by source changes
3. `RUN pnpm build` — only re-runs after source changes

### Static Build (Backend)

The backend builds with `CGO_ENABLED=0`: a pure-Go, statically linked binary with no C dependencies and no libc linkage concerns. The runtime image only needs `ca-certificates` and `curl` (plus Caddy and s6-overlay for the composite image). It ships no `tzdata` package: the container's OS zone is UTC, and the binary embeds its own timezone database for `[db].timezone`.

### Static Export (Frontend)

Next.js is configured with `output: "export"`, which produces a plain static site under `out/`. The runtime image copies `out/` to `/app/frontend`, and Caddy serves it directly and reverse-proxies API paths to the Go backend — there is no Node process in the runtime image.

### pnpm (Frontend)

pnpm is installed at build time with `npm install -g pnpm@<version>`, in both `docker/Dockerfile` and `devops/frontend.Dockerfile`. The version is read from `package.json`'s `packageManager` field during the build, so the two cannot drift. corepack is not used: Node stopped distributing it from v25, and pnpm's official image publishes no Alpine variant for the pinned version.

### Build Context Filtering

Every build surface — `docker/build.py` (production), the `devops/` dev compose files, and CI's `docker-publish.yml` — builds from the repo root, so the root `.dockerignore` is the only context filter; there are no subtree dockerignores.

No-slash patterns (`.env`, `*.log`) match the context root only, unlike gitignore where they match at any depth — nested local files therefore need explicit `**/` patterns: `**/.env*` and key material (`**/*.pem`, `**/*.key`, `**/id_rsa*`, …) keep local secrets out of the context even though git (and prek's detect-private-key) never sees them, and the `**/*.local*` families drop local variant configs (`docker/Caddyfile.local`, `docker/docker-compose.local.yml`). A future build that needs an in-tree file matching these patterns must add a `!` exception in the same change.

### Verified Inputs

The s6-overlay tarballs are checked before use: the noarch tarball through `ADD --checksum`, the per-architecture tarball through `sha256sum -c`, each against a sha256 literal in `docker/Dockerfile`. A version bump that skips the literals fails the build. Caddy's binary is copied from its official image, `caddy:${CADDY_VERSION}-alpine`, named by a global `ARG` and pinned by tag. pnpm is the one input with no literal of its own: see [pnpm (Frontend)](#pnpm-frontend).

### Build Cache

Registry-based build cache (`--cache-to`/`--cache-from`) is deliberately NOT used: builds against the internal registry gain nothing from cross-machine cache layers (single builder machine) and the `mode=max` cache blobs would just consume registry disk. Only the local build cache applies; `--no-cache` disables it. CI release builds use GitHub Actions cache (`type=gha`) instead — see `.github/workflows/docker-publish.yml`.

## Build Script (docker/build.py)

### Behavior

The script performs three functions in order:

1. **Environment inspection** — verifies all requirements are met before building
2. **Image build** — invokes `docker build` with the correct arguments, for the build host's platform
3. **Image push** (`--push` only) — invokes `docker push` once per tag

The script does **not** modify the environment. If requirements are not met, it exits with an error and instructions for manual resolution.

### Environment Checks

The following checks run before any build starts:

| Check                     | Command                                           | Failure |
| ------------------------- | ------------------------------------------------- | ------- |
| Docker daemon running     | `docker info`                                     | Exit 2  |
| Version string resolvable | `git describe --tags --always`                    | Exit 2  |
| Working tree clean        | `git status --porcelain=v1 --untracked-files=all` | Exit 2  |

### Version String

The `VERSION` build-arg — baked into the Go binary via `-X main.version` and reported at `/api/v1/version` — is the verbatim output of one command, run at the repository root:

```bash
git describe --tags --always
```

That command is the whole shared contract: `docker/build.py` runs it at build time, and the deploy playbook's dev version check (`devops/ansible/deploy.yml`) runs the same command on the deploying checkout — no shared script exists. The output is the tag name when HEAD is on a tag, `<tag>-<count>-g<hash>` after a tag, or the abbreviated commit hash in a repository with no tags yet, so pre-release dev builds each carry a distinct identity.

- **Clean trees only.** The build refuses when `git status --porcelain=v1 --untracked-files=all` prints anything, and the refusal includes the status lines naming the files in the way; committing or stashing restores the build. The version command runs before this check, so a directory that is not a repository, or a repository with no commits, fails with `git describe`'s own error — a build whose origin cannot be named is not built, and there is no fallback string.
- **The deploy side checks the version, not the tree.** The expected value depends only on the commit, so local edits on the deploying checkout after the build change nothing: the image contains the committed state, and a passing check is the correct result. Staging and production keep comparing against their pinned tag (MRFC 2026-12-13-clean-tree-version-strings).
- **Bare builds name what they are.** A build that bypasses `docker/build.py` and passes no `VERSION` build-arg — the local-acceptance compose, or a manual `docker build` — bakes `undefined`, the `ARG VERSION` default in `docker/Dockerfile`: the one word every path that cannot name a version reports (MRFC 2026-12-13-explicit-image-inputs-one-container-clock).

### CLI Flags

| Flag         | Description                               | Default                           |
| ------------ | ----------------------------------------- | --------------------------------- |
| `--push`     | Build, then push each tag to the registry | Load locally                      |
| `--registry` | Container registry address                | `192.168.5.200:5001`              |
| `--tags`     | Additional image tags                     | `main` only (always incl., dedup) |
| `--no-cache` | Disable all build cache                   | Cache enabled                     |
| `--verbose`  | Full build output (no progress bar)       | Compact progress                  |

`DEFAULT_REGISTRY` and the dev deployment's `registry` (`devops/ansible/group_vars/dev/vars.yml`) name the same internal registry: `--push` pushes to it, and the dev deployment pulls the `main` tag from it.

### Exit Codes

| Code | Meaning                                                                                                      |
| ---- | ------------------------------------------------------------------------------------------------------------ |
| 0    | Success                                                                                                      |
| 1    | Build or push failure (`docker build` or `docker push` failed)                                               |
| 2    | Environment check failure (Docker daemon unreachable, version unresolvable, dirty tree) or invalid arguments |

### Error Output Format

All environment errors follow this format:

```
ERROR:build:<description of the problem>
ERROR:build:HINT: <command or action to resolve>
ERROR:build:AGENT: Stop all subsequent actions. Report this error to the user. Do not attempt to resolve automatically.
```

## Build Workflows

### Normal Flow: Build and Load Locally

```bash
# Build the image for the build host's platform
python3 docker/build.py

# Build with verbose output
python3 docker/build.py --verbose
```

1. Script checks environment (Docker daemon)
2. Runs `docker build`
3. Image available locally as `markpost:main` (plus any `--tags`)

### Normal Flow: Build and Push to Registry

```bash
# Push to the default registry, tagged main
python3 docker/build.py --push

# Push with an additional tag
python3 docker/build.py --push --tags 0.1.3
```

1. Script checks environment (Docker daemon)
2. Runs `docker build` under registry-prefixed tags; the image lands in the local daemon
3. Runs `docker push` once per tag, in tag order
4. Image in the registry under every tag

### Abnormal Flow: Environment Failure

```bash
$ python3 docker/build.py --push
ERROR:build:Docker daemon is not running or not accessible.
ERROR:build:HINT: Start Docker (e.g., sudo systemctl start docker) and ensure your user is in the docker group.
ERROR:build:AGENT: Stop all subsequent actions. Report this error to the user. Do not attempt to resolve automatically.
```

The script exits with code 2. No build is attempted. The user (or AI agent) must resolve the environment issue before retrying.

### Abnormal Flow: Push Failure

```bash
$ python3 docker/build.py --push
ERROR:build:Push failed for 192.168.5.200:5001/markpost:main (exit code 1)! The image is in the local daemon: push the remaining tags again without rebuilding.
```

The script exits with code 1. The build already succeeded, so the image stays in the local daemon under its registry-prefixed tags: `docker push <image>` sends the tags the registry is missing. With several `--tags`, the script stops at the first failure, and the tags pushed before it are already in the registry.

### Abnormal Flow: Build Failure

```bash
$ python3 docker/build.py
ERROR:build:Build failed (exit code 1)!
```

The script exits with code 1. The `docker build` error output is visible in stderr. The user should inspect the output for compilation or dependency errors.
