#!/usr/bin/env python3
"""Caddyfile gates over the one-core wrapper family (prek hooks caddy-fmt,
caddy-validate, caddy-purity, caddy-equivalence).

Every Caddyfile in the repository is a wrapper over docker/caddy/core — global
options, `import core`, one site block — and the image bakes the core at
/etc/caddy/core. The gates hold that shape:

  fmt          caddy fmt; rewrites in place and exits 1 when it changed a file
  validate     caddy validate, each wrapper staged beside the core so the
               import resolves
  purity       a wrapper holds nothing but global options, imports and one site
               block, and no routing directive appears outside the core and
               the host-gateway site block
  equivalence  docker/Caddyfile and Caddyfile.plain adapt to the same JSON

caddy always runs from the official image tagged with CADDY_VERSION in
docker/Dockerfile — the binary the shipped image carries. Without docker a
gate skips with a notice; under CI the same absence fails the run, so a
missing tool can skip a local run but never disarm CI.
"""

from __future__ import annotations

import argparse
import difflib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

import ansible_fixtures

ROOT = Path(__file__).resolve().parent.parent
CORE = "docker/caddy/core"
GATEWAY_BLOCK = "devops/ansible/templates/markpost.caddy.j2"
# The two files that describe the same site: the image default, and the wrapper
# dev and staging deploy.
EQUIVALENT = ("docker/Caddyfile", "devops/ansible/templates/Caddyfile.plain")
SWEEP_DIRS = ("docker", "devops", "scripts", "e2e")

# Every directive that shapes a request or its response: the HTTP directives
# caddy 2.9 orders (caddyconfig/httpcaddyfile/directives.go,
# defaultDirectiveOrder) plus handle_errors. Extend the set when CADDY_VERSION
# moves to a release that adds one.
ROUTING_DIRECTIVES = frozenset(
    """abort acme_server basicauth basic_auth copy_response copy_response_headers
    encode error file_server forward_auth fs handle handle_errors handle_path
    header intercept invoke log_append log_name log_skip map metrics method
    php_fastcgi push redir request_body request_header respond rewrite
    reverse_proxy root route skip_log templates tracing try_files uri vars""".split()
)

COMMENT = re.compile(r"(^|\s)#.*$")
DIRECTIVE_LINE = re.compile(r"^\s*([A-Za-z_][A-Za-z0-9_.-]*)(\s|\{|$)")


class Unavailable(Exception):
    """A tool the gate needs is missing; the caller decides whether that skips or fails."""


def caddy_version(dockerfile: str) -> str:
    """Return the caddy image tag the repository ships, e.g. "2.9.1"."""
    for line in dockerfile.splitlines():
        if line.startswith("ARG CADDY_VERSION="):
            return line.split("=", 1)[1].strip().lstrip("v")
    raise Unavailable("CADDY_VERSION is not declared in docker/Dockerfile")


def caddy_image() -> str:
    """The pinned caddy image, pulled when absent; Unavailable when docker cannot provide it."""
    if shutil.which("docker") is None:
        raise Unavailable("docker is not installed")
    image = f"caddy:{caddy_version((ROOT / 'docker/Dockerfile').read_text())}"
    # A cached image keeps an offline machine working; the pull costs nothing once it is local.
    present = subprocess.run(["docker", "image", "inspect", image], capture_output=True)
    if present.returncode and subprocess.run(["docker", "pull", image], capture_output=True).returncode:
        raise Unavailable(f"docker cannot provide {image}")
    return image


def docker(
    mounts: list[tuple[str, str, bool]], *args: str, user: str | None = None, entrypoint: str = "caddy"
) -> subprocess.CompletedProcess:
    """Run caddy in the pinned image with no network; `mounts` are (host, container, writable).

    The container keeps the image's root user because validating a `tls
    internal` wrapper provisions a CA under the image's /data; host paths are
    read-only unless a mount says otherwise.
    """
    cmd = ["docker", "run", "--rm", "--network", "none", "--entrypoint", entrypoint]
    if user:
        cmd += ["--user", user]
    for host, container, writable in mounts:
        cmd += ["-v", f"{host}:{container}" + ("" if writable else ":ro")]
    return subprocess.run(cmd + [caddy_image(), *args], capture_output=True, text=True)


def caddy_errors(result: subprocess.CompletedProcess) -> str:
    """caddy's stderr without its info-level log lines."""
    kept = [line for line in result.stderr.splitlines() if line and not line.startswith('{"level":"info"')]
    return "\n".join(kept) or f"caddy exited with status {result.returncode}"


def repo_files(*only: str) -> list[str]:
    """Tracked and untracked (not ignored) paths, optionally limited to `only`."""
    out = subprocess.run(
        ["git", "ls-files", "--cached", "--others", "--exclude-standard", "--", *only],
        cwd=ROOT, capture_output=True, text=True, check=True,
    )
    return sorted(set(out.stdout.splitlines()))


def caddyfiles() -> list[str]:
    """Every Caddyfile in the tree, by the filename convention: a basename `Caddyfile*`."""
    return [p for p in repo_files() if p.rsplit("/", 1)[-1].startswith("Caddyfile") and (ROOT / p).is_file()]


def wrappers(jinja: bool) -> list[str]:
    """Caddyfiles that are plain files, or the `.j2` ones when `jinja`."""
    return [p for p in caddyfiles() if p.endswith(".j2") == jinja]


def rendered(*templates: str) -> list[tuple[str, str]]:
    """(label, text) of every distinct render of `templates` over the template check's scenarios.

    `templates` are repository paths; labels keep them so a failure names the file.
    """
    if not templates:
        return []
    fixtures = ansible_fixtures.load()
    if fixtures is None:
        raise Unavailable("jinja2 or PyYAML is missing, so .j2 templates cannot be rendered")
    seen: dict[str, str] = {}
    for name in templates:
        for label, overrides in fixtures.SCENARIOS.items():
            text = ansible_fixtures.render(fixtures, name.rsplit("/", 1)[-1], overrides)
            seen.setdefault(text, f"{name} [{label}]")
    return [(label, text) for text, label in seen.items()]


def stage(tmp: str, name: int | str, text: str) -> Path:
    """Write `text` beside a copy of the core under `tmp`; return the directory holding both."""
    home = Path(tmp) / str(name) / "etc" / "caddy"
    home.mkdir(parents=True)
    shutil.copy(ROOT / CORE, home / "core")
    (home / "Caddyfile").write_text(text)
    return home


def report(gate: str, failures: list[str]) -> int:
    for failure in failures:
        print(f"[caddyfiles] {gate}: {failure}", file=sys.stderr)
    return 1 if failures else 0


def code_lines(text: str) -> list[tuple[int, str]]:
    """(line number, code) for every line that is neither blank nor a comment."""
    lines = []
    for number, raw in enumerate(text.splitlines(), 1):
        code = COMMENT.sub("", raw).strip()
        if code:
            lines.append((number, code))
    return lines


def wrapper_violations(text: str) -> list[str]:
    """Every way a Caddyfile breaks the wrapper grammar; empty for a pure wrapper.

    A pure wrapper is an optional global-options block, top-level `import core`
    lines, and exactly one site block holding only `import` and `tls` lines.
    """
    lines = code_lines(text)
    problems: list[str] = []
    size, i = len(lines), 0

    def at(index: int, message: str) -> None:
        where = f"line {lines[index][0]}" if index < size else f"after line {lines[-1][0]}"
        problems.append(f"{where}: {message}")

    def block_end(open_line: int, on_body_line) -> int | None:
        """Index just past the `}` closing the block opened at `open_line`, or None if it never closes.

        `on_body_line` sees the block's own lines; the body of a nested block
        is reported through its opening line and skipped.
        """
        depth = 1
        for index in range(open_line + 1, size):
            code = lines[index][1]
            if code == "}":
                depth -= 1
                if depth == 0:
                    return index + 1
            elif code.endswith("{"):
                if depth == 1:
                    on_body_line(index)
                depth += 1
            elif depth == 1:
                on_body_line(index)
        return None

    if not lines:
        return ["the file is empty"]

    if lines[i][1] == "{":
        end = block_end(i, lambda index: None)
        if end is None:
            problems.append(f"line {lines[0][0]}: unterminated global options block")
            return problems
        i = end

    while i < size and lines[i][1].split()[0] == "import":
        if lines[i][1].split()[1:] != ["core"]:
            at(i, "a top-level import is `import core`")
        i += 1

    if i == size:
        problems.append("no site block")
        return problems
    if not lines[i][1].endswith("{"):
        at(i, "expected a site address ending with `{`")
        return problems
    if lines[i][1].startswith("("):
        at(i, f"snippet definitions belong in {CORE}")
        return problems

    def site_line(index: int) -> None:
        directive = lines[index][1].split()[0]
        if directive not in ("import", "tls"):
            at(index, f"`{directive}` is routing; a site block holds only import and tls")
        if lines[index][1].endswith("{"):
            at(index, f"blocks inside the site block belong in {CORE}")

    end = block_end(i, site_line)
    if end is None:
        problems.append(f"after line {lines[-1][0]}: unterminated site block")
    elif end < size:
        at(end, "a wrapper holds exactly one site block")
    return problems


def routing_directive_lines(text: str) -> list[tuple[int, str]]:
    """(line number, directive) for every line that starts with a routing directive."""
    hits = []
    for number, raw in enumerate(text.splitlines(), 1):
        match = DIRECTIVE_LINE.match(COMMENT.sub("", raw))
        if match and match.group(1) in ROUTING_DIRECTIVES:
            hits.append((number, match.group(1)))
    return hits


def carries_caddyfile_syntax(path: str) -> bool:
    """Whether `path` is a place Caddyfile syntax lives, by the repository's conventions."""
    name = path.rsplit("/", 1)[-1]
    return (
        name.startswith("Caddyfile")
        or name.endswith((".caddy", ".j2", ".Dockerfile"))
        or name == "Dockerfile"
        or path.startswith("docker/caddy/")
    )


def sweep(root: Path, paths: list[str], exempt: tuple[str, ...] = ()) -> list[str]:
    """Routing directives outside the core and the host-gateway site block, as `path:line: …`."""
    hits = []
    for path in paths:
        if path in (CORE, GATEWAY_BLOCK) or path in exempt or not carries_caddyfile_syntax(path):
            continue
        try:
            data = (root / path).read_bytes()
        except OSError:
            continue
        if b"\0" in data:
            continue
        for number, directive in routing_directive_lines(data.decode()):
            hits.append(f"{path}:{number}: `{directive}` routes traffic; routing lives in {CORE}")
    return hits


def gate_fmt(paths: list[Path]) -> int:
    """Format `paths` in place; print each rewrite and exit 1 when any file changed."""
    paths = [ROOT / path if not path.is_absolute() else path for path in paths]
    before = {path: path.read_text() for path in paths}
    result = docker(
        [(str(ROOT), str(ROOT), True)],
        "-c", 'for f in "$@"; do caddy fmt --overwrite "$f" || exit 1; done', "_", *map(str, paths),
        # The fixer writes through a read-write mount of the tree as the
        # invoking user, so a rewritten file keeps its owner and mode.
        user=f"{os.getuid()}:{os.getgid()}", entrypoint="sh",
    )
    if result.returncode:
        print(caddy_errors(result), file=sys.stderr)
        return result.returncode
    changed = []
    for path, old in before.items():
        new = path.read_text()
        if new != old:
            changed.append(path)
            name = path.relative_to(ROOT).as_posix()
            sys.stdout.writelines(
                difflib.unified_diff(old.splitlines(True), new.splitlines(True), f"a/{name}", f"b/{name}")
            )
    if changed:
        print("caddy fmt rewrote the files above; review and restage them", file=sys.stderr)
    return 1 if changed else 0


def gate_validate() -> int:
    """Validate every wrapper; the host-gateway site block only adapts, its certificates being host files."""
    targets = [(path, (ROOT / path).read_text()) for path in wrappers(jinja=False)]
    targets += rendered(*wrappers(jinja=True))
    failures = []
    with tempfile.TemporaryDirectory() as tmp:
        for number, (label, text) in enumerate(targets):
            home = stage(tmp, number, text)
            result = docker(
                [(str(home), "/etc/caddy", False)],
                "validate", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile",
            )
            if result.returncode:
                failures.append(f"{label} does not validate\n{caddy_errors(result)}")
        for number, (label, text) in enumerate(rendered(GATEWAY_BLOCK)):
            home = stage(tmp, f"gateway{number}", text)
            result = docker(
                [(str(home), "/etc/caddy", False)],
                "adapt", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile",
            )
            if result.returncode:
                failures.append(f"{label} does not adapt\n{caddy_errors(result)}")
    return report("validate", failures)


def gate_purity() -> int:
    """Fail a wrapper holding anything beyond the wrapper grammar, and any routing outside the core."""
    failures = []
    # The sweep is the backstop for a plain wrapper, so one the grammar already
    # judged is swept only while its grammar is clean.
    judged = []
    for path in wrappers(jinja=False):
        problems = wrapper_violations((ROOT / path).read_text())
        failures += [f"{path}: {problem}" for problem in problems]
        if problems:
            judged.append(path)
    for label, text in rendered(*wrappers(jinja=True)):
        failures += [f"{label}: {problem}" for problem in wrapper_violations(text)]
    return report("purity", failures + sweep(ROOT, repo_files(*SWEEP_DIRS), exempt=tuple(judged)))


def gate_equivalence() -> int:
    """Fail when the image default and Caddyfile.plain adapt differently.

    Both adapt from the same container path in separate runs: the adapted JSON
    names the config file in the file server's hide list.
    """
    adapted: dict[str, str] = {}
    with tempfile.TemporaryDirectory() as tmp:
        for number, path in enumerate(EQUIVALENT):
            home = stage(tmp, number, (ROOT / path).read_text())
            result = docker(
                [(str(home), "/etc/caddy", False)],
                "adapt", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile",
            )
            if result.returncode:
                return report("equivalence", [f"{path} does not adapt\n{caddy_errors(result)}"])
            adapted[path] = result.stdout
    if len(set(adapted.values())) == 1:
        return 0
    left, right = (pretty(adapted[path]) for path in EQUIVALENT)
    diff = "".join(difflib.unified_diff(left.splitlines(True), right.splitlines(True), *EQUIVALENT))
    return report("equivalence", [f"adapt differently\n{diff}"])


def pretty(adapted: str) -> str:
    """The adapted JSON, indented, so a difference reads line by line."""
    return json.dumps(json.loads(adapted), indent=2, sort_keys=True) + "\n"


GATES = {"fmt": None, "validate": gate_validate, "purity": gate_purity, "equivalence": gate_equivalence}


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("gate", choices=sorted(GATES))
    parser.add_argument("paths", nargs="*", type=Path, help="files for the fmt gate to format")
    args = parser.parse_args()
    try:
        if args.gate == "fmt":
            return gate_fmt(args.paths)
        return GATES[args.gate]()
    except Unavailable as exc:
        print(f"[caddyfiles] {args.gate} skipped: {exc}", file=sys.stderr)
        # A local run without the tool skips; CI must not pass on a skipped gate.
        return 1 if os.environ.get("CI") else 0


if __name__ == "__main__":
    sys.exit(main())
