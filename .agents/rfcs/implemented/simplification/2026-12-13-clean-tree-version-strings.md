# RFC: Version strings from clean trees, git describe verbatim

Status: implemented

English | [中文](2026-12-13-clean-tree-version-strings.zh.md)

Supersedes [the dirty-tree digest version strings](../../archived/bug-fix/2026-09-03-dirty-tree-image-version-string.md).

## Problem

Every image carries a version string baked into its Go binary at build time (`-X main.version`, reported at `/api/v1/version`). After a dev deployment, the deploy check compares the string the running image reports against the expected string computed on the deploying checkout; equality is the proof that the container runs that checkout's code.

`scripts/build_version.py` computed that string for both sides. On a clean tree it returned the output of `git describe --tags --always`. On a dirty tree it appended a content digest — a SHA-256 over the tracked diff, the status listing, and the contents of every untracked file, with diff-affecting git configuration pinned. The digest served one purpose: to give different dirty builds of the same commit different version strings. That purpose required dirty builds to exist at all.

The deployment workflow is trunk-based: work merges into `main`, and every build and every deploy runs from a committed, clean checkout. Building from uncommitted work is outside the workflow. The digest guarded no supported path, while its costs stayed real: a script two consumers must invoke identically, hashing and configuration pinning kept deterministic, and a unit-test suite to maintain.

## Decision

- **Clean trees only.** `docker/build.py` refuses to build when `git status --porcelain=v1 --untracked-files=all` prints anything, and the refusal includes what it printed, so the operator sees which files are in the way. Committing or stashing restores the build.
- **The version string is git's output, verbatim.** It is exactly what `git describe --tags --always` prints at the repository root: the tag name when HEAD is on a tag, `<tag>-<count>-g<hash>` after a tag, or the abbreviated commit hash in a repository with no tags yet — pre-release dev builds each carry a distinct identity without any release tag.
- **No fallback string.** A directory that is not a git repository, or a repository with no commits, fails the build; the version command runs before the clean check, so this failure is describe's own error, not a misleading dirty listing. A build whose origin cannot be named is not built.
- **One command, spelled once, run by both consumers.** `docker/build.py` resolves the string at build time; the dev deploy computes the expected version on the deploying checkout with the same `git describe --tags --always`. The command itself is the shared contract, recorded in `specs/docker/build-specification.md`; no shared script exists.
- **The deploy side checks the version, not the tree.** The expected value depends only on the commit, so local edits on the deploying checkout after the build change nothing: the image contains the committed state, and the check reports a match, correctly. Staging and production keep comparing against their pinned tag.
- **The digest machinery is gone.** `scripts/build_version.py`, its unit tests, and the prek hook that ran them no longer exist.

## Verification

The two gates are shipped behavior of `docker/build.py`: `git describe --tags --always` runs first and its failure is the build's failure, then `git status --porcelain=v1 --untracked-files=all` printing anything refuses the build with the status lines in the refusal — both exit 2, environment check failure. The dev playbook computes the expected version with the same command on the deploying checkout, so the `/api/v1/version` check compares the running image against the commit it was built from. The command spelling lives in [`specs/docker/build-specification.md`](../../../../specs/docker/build-specification.md), the one home both sides spell from.

## Alternatives considered

**Keep the digest scheme.** It distinguishes dirty builds of one commit, but the workflow has no dirty builds to distinguish: every input the digest protects is unreachable, while the script, the hashing, and the pinning remain to maintain. A mechanism whose only case is forbidden loses to not having the mechanism.

**Reject dirty trees but keep the shared script.** The refusal is right, but the script's remaining job is running one git command that both consumers can spell directly. Sharing a command through code adds a dependency without adding any guarantee the command itself lacks.

**`git describe --tags --dirty`.** The built-in flag ignores untracked files, so a tree that is clean except for untracked files builds as clean — while untracked files do enter the Docker build context whenever `.dockerignore` admits them. A gate that misses files the image can contain is not an honest gate; the explicit status listing is.

**Fail on repositories without tags.** A project before its first release tag still builds and deploys dev images, and the abbreviated hash names each commit uniquely. Failing there would block the only pre-release identity available, for no benefit.

## Consequences

What the change bought: the version string becomes an exact name for what the image contains — no digest machinery, no hashing determinism to maintain, no shared script keeping two consumers in lockstep; the build refuses instead of guessing when its origin cannot be named.

What it costs:

- **No dirty builds at all.** The operator commits or stashes first. That is the intent: the version string becomes an exact name for what the image contains.
- **A dirty deploying checkout does not fail the dev check.** Local edits made after the build are not in the image, so a passing check is the correct result; the check proves the image matches the commit and says nothing about the working tree.
- **The two consumers agree by spelling, not by shared code.** If one side's command drifts, the first dev deploy fails with a loud version mismatch. The check doubles as its own tripwire, at the cost of one failed deploy instead of a prevented build.
