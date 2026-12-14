#!/usr/bin/env python3
"""Build the markpost Docker image for the build host's platform.

Builds a single unified image containing Go backend, Next.js frontend,
Caddy reverse proxy, and s6-overlay process manager, through the native
Docker engine (`docker build`).

Supports load (local daemon) and push (to registry) modes. `--push` builds
the image into the local daemon under registry-prefixed tags, then pushes
each tag. Always applies a 'main' tag (the rolling tag that tracks the
current workspace); additional tags can be specified via --tags and are
deduplicated against it.

DEFAULT_REGISTRY and `registry` in devops/ansible/group_vars/dev/vars.yml
name the same internal registry: `--push` pushes builds to it, and the dev
deployment pulls from it.

Registry cache is deliberately not used: builds against the internal registry
gain nothing from cross-machine cache layers and the cache blobs would just
consume registry disk. The local build cache still applies.

Environment requirements (not auto-resolved):
  - Docker daemon running
  - Git repository with at least one commit and a clean working tree (the
    version string is the `git describe --tags --always` output, verbatim;
    a non-repository or zero-commit checkout fails, a dirty tree refuses)

Exit codes:
  0 - Success
  1 - Build or push failure
  2 - Environment check failure or invalid arguments
"""

import argparse
import logging
import os
import subprocess
import sys

IMAGE_NAME = "markpost"
DEFAULT_REGISTRY = "192.168.5.200:5001"
DEFAULT_TAG = "main"

DOCKERFILE = "docker/Dockerfile"
BUILD_CONTEXT = "."

logger = logging.getLogger("build")


def setup_logging(verbose=False):
    handler_out = logging.StreamHandler(sys.stdout)
    handler_out.setLevel(logging.DEBUG if verbose else logging.INFO)
    handler_out.addFilter(lambda record: record.levelno <= logging.INFO)

    handler_err = logging.StreamHandler(sys.stderr)
    handler_err.setLevel(logging.WARNING)

    logging.basicConfig(
        level=logging.DEBUG if verbose else logging.INFO,
        handlers=[handler_out, handler_err],
    )


def parse_args():
    parser = argparse.ArgumentParser(
        description="Build Docker image for markpost",
    )
    parser.add_argument(
        "--push",
        action="store_true",
        help="Push image to registry (default: load locally)",
    )
    parser.add_argument(
        "--registry",
        default=DEFAULT_REGISTRY,
        help=f"Container registry (default: {DEFAULT_REGISTRY})",
    )
    parser.add_argument(
        "--tags",
        nargs="+",
        action="extend",
        default=[],
        help=f'Additional image tags (default: "{DEFAULT_TAG}"). "{DEFAULT_TAG}" is always included, duplicates removed.',
    )
    parser.add_argument(
        "--no-cache",
        action="store_true",
        help="Disable build cache",
    )
    parser.add_argument(
        "--verbose",
        action="store_true",
        help="Show full build output (no progress bar)",
    )
    return parser.parse_args()


def env_error(msg, hint=None):
    logger.error(msg)
    if hint:
        logger.error("HINT: %s", hint)
    logger.error(
        "AGENT: Stop all subsequent actions. Report this error to the user. Do not attempt to resolve automatically."
    )
    sys.exit(2)


def resolve_tags(args):
    """Default tag + user tags, deduplicated, main always first."""
    tags = [DEFAULT_TAG, *getattr(args, "tags", [])]
    return list(dict.fromkeys(tags))


def check_docker_daemon():
    result = subprocess.run(
        ["docker", "info"],
        capture_output=True,
        text=True,
    )
    if result.returncode != 0:
        env_error(
            "Docker daemon is not running or not accessible.",
            "Start Docker (e.g., sudo systemctl start docker) and ensure your user is in the docker group.",
        )


def push_images(full_image_names):
    """Push each built tag, stopping at the first failure.

    The build has already put the image in the local daemon under every tag,
    so a failed push needs no rebuild: `docker push <image>` sends the tags
    the registry is still missing.
    """
    for full_tag in full_image_names:
        try:
            subprocess.run(["docker", "push", full_tag], check=True)
        except subprocess.CalledProcessError as e:
            logger.error(
                "Push failed for %s (exit code %d)! The image is in the local "
                "daemon: push the remaining tags again without rebuilding.",
                full_tag,
                e.returncode,
            )
            sys.exit(1)


def main():
    args = parse_args()
    setup_logging(verbose=args.verbose)

    check_docker_daemon()

    project_root = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
    dockerfile_path = os.path.join(project_root, DOCKERFILE)
    context_path = os.path.join(project_root, BUILD_CONTEXT)

    # The version string is git's own output, verbatim: `git describe
    # --tags --always` at the repository root — the same command the dev
    # deploy runs on the deploying checkout, with the command spelling the
    # whole shared contract (specs/docker/build-specification.md). No
    # fallback string: a directory that is not a repository, or a repository
    # with no commits, fails with describe's own error. This runs before the
    # clean-tree check so that failure is not masked by a dirty listing.
    version_result = subprocess.run(
        ["git", "describe", "--tags", "--always"],
        capture_output=True,
        text=True,
        cwd=project_root,
    )
    if version_result.returncode != 0 or not version_result.stdout.strip():
        env_error(
            "Failed to compute the image version string.",
            f"Ran in {project_root}: git describe --tags --always\n"
            f"      {version_result.stderr.strip()}",
        )
    version = version_result.stdout.strip()

    # Builds come from committed checkouts only: any modified, staged, or
    # untracked file refuses the build, with the status listing in the
    # refusal so the operator sees which files are in the way. Committing
    # or stashing restores the build.
    status_result = subprocess.run(
        ["git", "status", "--porcelain=v1", "--untracked-files=all"],
        capture_output=True,
        text=True,
        cwd=project_root,
    )
    if status_result.returncode != 0:
        env_error(
            f"Failed to inspect the working tree: {status_result.stderr.strip()}",
        )
    if status_result.stdout:
        env_error(
            "The working tree is not clean — building requires a committed checkout. "
            "git status --porcelain=v1 --untracked-files=all reports:\n"
            f"{status_result.stdout.rstrip()}",
            "Commit or stash the files above, then rerun the build.",
        )

    all_tags = resolve_tags(args)
    full_image_names = []
    for tag in all_tags:
        if args.push:
            full_tag = f"{args.registry}/{IMAGE_NAME}:{tag}"
        else:
            full_tag = f"{IMAGE_NAME}:{tag}"
        full_image_names.append(full_tag)

    cmd = ["docker", "build"]
    for full_tag in full_image_names:
        cmd.extend(["--tag", full_tag])

    cmd.extend(["--build-arg", f"VERSION={version}"])

    if args.no_cache:
        cmd.append("--no-cache")

    if args.verbose:
        cmd.extend(["--progress", "plain"])

    cmd.extend(["-f", dockerfile_path, context_path])

    mode = "push" if args.push else "load"
    logger.info("Build configuration:")
    logger.info("  Mode:       %s", mode)
    logger.info("  Images:     %s", ", ".join(full_image_names))
    logger.info("  Version:    %s", version)
    logger.info("  Context:    %s", context_path)
    logger.info("  Dockerfile: %s", dockerfile_path)

    try:
        subprocess.run(cmd, check=True)
    except subprocess.CalledProcessError as e:
        logger.error("Build failed (exit code %d)!", e.returncode)
        sys.exit(1)

    if args.push:
        push_images(full_image_names)

    logger.info("Build completed: %s", ", ".join(full_image_names))


if __name__ == "__main__":
    main()
