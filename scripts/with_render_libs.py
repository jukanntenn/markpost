#!/usr/bin/env python3
"""Run a config gate under a Python that has jinja2 and PyYAML.

Usage: with_render_libs.py <script> [args...]

The gates that render the deploy templates need those two libraries. The
interpreter this launcher starts under is used when it already has them;
otherwise the command runs again through `uvx --with`, so a runner needs
nothing from its system Python. A machine with neither fails with the
installer's own error instead of skipping: a gate that skips for want of a
library passes hollow.
"""

from __future__ import annotations

import subprocess
import sys

LIBRARIES = ["jinja2>=3.1,<4", "pyyaml>=6,<7"]


def has_libraries() -> bool:
    try:
        import jinja2  # noqa: F401
        import yaml  # noqa: F401
    except ImportError:
        return False
    return True


def main() -> int:
    script, *args = sys.argv[1:]
    if has_libraries():
        return subprocess.call([sys.executable, script, *args])
    command = ["uvx", *(flag for library in LIBRARIES for flag in ("--with", library)), "python", script, *args]
    return subprocess.call(command)


if __name__ == "__main__":
    sys.exit(main())
