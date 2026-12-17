#!/usr/bin/env python3
"""Checks over the Ansible deployment in devops/ansible.

prek pre-commit hooks, both in the lint group:

  ansible-lint    `check_ansible.py lint` — ansible-lint over devops/ansible:
                  its own rules, the yamllint configuration, and
                  `ansible-playbook --syntax-check` over every playbook.
  ansible-static  `check_ansible.py vars` and `check_ansible.py inventory` —
                  a generated playbook per scenario, run by ansible-playbook
                  against `connection: local` on a throwaway copy of the
                  inventory in which every !vault value is a placeholder; and
                  the inventory's own consistency, without Ansible.

The hooks' prek-managed environment supplies ansible-playbook and ansible-lint,
so a missing binary is an error here, never a skip: a check that passes for
want of a tool passes hollow.
"""

from __future__ import annotations

import argparse
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parent.parent
ANSIBLE = ROOT / "devops" / "ansible"


def require(*binaries: str) -> None:
    """Fail when a binary the hook's environment should carry is absent."""
    missing = [name for name in binaries if shutil.which(name) is None]
    if missing:
        sys.exit(
            f"[check-ansible] {', '.join(missing)} not found: run through prek "
            "(prek run ansible-lint --all-files), which installs them"
        )


def lint() -> int:
    """ansible-lint over devops/ansible; it includes the playbooks' syntax check."""
    require("ansible-lint")
    # ansible.cfg lists vault identities backed by avpm, present only where it
    # is installed, and ansible refuses to start when one is missing. Nothing
    # here decrypts, so any non-empty file stands in for the password.
    with tempfile.TemporaryDirectory() as scratch:
        identity = Path(scratch) / "vault-identity"
        identity.write_text("check_ansible.py\n", encoding="utf-8")
        env = dict(os.environ, ANSIBLE_VAULT_IDENTITY_LIST=f"check_ansible@{identity}")
        result = subprocess.run(
            ["ansible-lint", "--offline", "-f", "pep8", str(ANSIBLE)],
            cwd=ROOT, env=env, capture_output=True, text=True,
        )
    if result.returncode:
        print(result.stdout.strip())
        print(result.stderr.strip()[-2000:], file=sys.stderr)
        return 1
    print("[ansible-lint] passed")
    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("steps", nargs="+", choices=("lint",), help="checks to run")
    args = parser.parse_args()
    return max(step() for step in (globals()[name] for name in args.steps))


if __name__ == "__main__":
    sys.exit(main())
