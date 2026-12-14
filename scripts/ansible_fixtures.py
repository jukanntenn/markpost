#!/usr/bin/env python3
"""Render fixtures of scripts/check-ansible-templates.py, for the config gates.

That script is not importable by name, and it exits with status 0 while loading
when jinja2 or PyYAML is missing. A gate that needs its rendered scenarios
loads it through here and decides for itself what the missing dependency means.
"""

from __future__ import annotations

import importlib.util
from pathlib import Path
from types import ModuleType

TEMPLATES = Path(__file__).resolve().parent.parent / "devops" / "ansible" / "templates"


def load() -> ModuleType | None:
    """Return the template check's module, or None when jinja2 or PyYAML is missing."""
    script = Path(__file__).with_name("check-ansible-templates.py")
    spec = importlib.util.spec_from_file_location("check_ansible_templates", script)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    try:
        spec.loader.exec_module(module)
    except SystemExit:
        return None
    return module


def render(module: ModuleType, template: str, overrides: dict) -> str:
    """Render `template` as ansible.builtin.template does, over the check's base vars."""
    import jinja2

    env = jinja2.Environment(loader=jinja2.FileSystemLoader(TEMPLATES), **module.JINJA_KWARGS)
    return env.get_template(template).render(module.BASE_VARS | overrides)
