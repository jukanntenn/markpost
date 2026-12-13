# RFC: Docker builds through the native engine, host platform only

Status: proposed

English | [中文](2026-12-13-native-single-platform-docker-build.zh.md)

Partially supersedes [the multi-arch build leg of the unified image](../../implemented/process/2026-06-06-single-multi-arch-image-with-caddy.md): the unified image, the Caddy edge, and the CI multi-arch release path stand; the local cross-platform build does not.

## Problem

`docker/build.py` builds through docker buildx and carries what cross-platform builds need: platform resolution from flags and from the host, inspection of the active builder's platform support, verification that QEMU emulators for foreign architectures are registered, and a builder bootstrap path. Every local build passes through this machinery.

Every build host and every server runs amd64, so no supported path ever builds a foreign architecture.

## Proposal

- **Native engine, host platform.** `docker/build.py` builds with `docker build`. buildx, the builder inspection, the QEMU checks, and the bootstrap path are gone; the image is built for the platform the build host runs.
- **No platform selection.** `--platform`, `--all-platforms`, and every platform alias, map, and host-detection helper are removed. Nothing replaces them.
- **Push builds, then pushes.** `--push` builds the image into the local daemon under registry-prefixed tags, then runs `docker push` once per tag. Without `--push`, the build lands in the local daemon under `markpost:<tag>`.
- **Build and deploy share one registry.** `DEFAULT_REGISTRY` in `docker/build.py` and `registry` in `devops/ansible/group_vars/dev/vars.yml` name the same internal registry: `--push` pushes builds to it, the dev deployment pulls from it. The concrete address is deployment configuration and moves with the environment; this decision pins the coupling, not the address.
- **The release path is untouched.** The CI workflow that publishes multi-architecture images to Docker Hub does not use `docker/build.py` and does not change.

## Alternatives considered

**Keep buildx for single-platform builds.** buildx with the host platform alone produces the same image, but then every build still requires the plugin and a configured builder. `docker build` reaches the same result through the engine every docker installation already has; the dependency buys nothing the native command lacks.

**Pin `--platform linux/amd64` in the build.** An explicit platform would stop a non-amd64 build host from silently producing non-amd64 images under the same tag. Every build host is amd64, and no supported path needs the platform-selection surface the flag would keep. If a non-amd64 build host ever appears, restoring explicit platform selection is the reintroduction condition.

## Acceptance criteria

- `python3 docker/build.py` from a clean checkout builds `markpost:main` for the host platform through the native engine — no buildx invocation, no platform or QEMU checks.
- `python3 docker/build.py --push` pushes `markpost:main` to the registry named by `DEFAULT_REGISTRY`; the dev deployment pulls from that registry and its version check passes.
- No flag, constant, or code path for platforms, builders, or QEMU remains in `docker/build.py`.
- The CI Docker Hub workflow still publishes multi-architecture images.

## Risks

- **A non-amd64 build host produces non-amd64 images under the same `main` tag.** Every build host is amd64; accepting this is part of the decision, and the arrival of a non-amd64 build host is the reintroduction condition for platform selection.
- **A failed push leaves the built image in the local daemon.** The build succeeded, the push failed, the script exits non-zero; the recovery is pushing again without rebuilding. Two steps trade buildx's single-command push for one dependency fewer.
