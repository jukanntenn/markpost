#!/usr/bin/env python3
"""Unit tests for the compose shape gate in scripts/check_compose_shape.py (stdlib unittest + PyYAML).

Hermetic: every case starts from a compose document that matches a standard
and changes one thing; the gate must name exactly that change. The last class
reads the repository's own template, because that is what CI gates.
"""

from __future__ import annotations

import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).parent))

import check_compose_shape as check  # noqa: E402  (imports SCRIPT's module)

if check.yaml is None:  # the module tolerates a missing PyYAML so the gate can report it
    raise SystemExit("PyYAML is missing; run the suite through `uvx --with pyyaml python`")

CAP = {"driver": "json-file", "options": {"max-size": "10m", "max-file": "3"}}
PROBE = "CMD-SHELL pg_isready -h /var/run/postgresql -U markpost"
GUCS = [
    "postgres", "-c", "shared_buffers=256MB", "-c", "max_connections=50", "-c",
    "effective_cache_size=1GB", "-c", "maintenance_work_mem=128MB", "-c", "synchronous_commit=off",
]


def compose(**changes) -> dict:
    """A compose document matching the standard, with `changes` applied to its postgres service."""
    postgres = {
        "image": "postgres:17-alpine",
        "command": list(GUCS),
        "volumes": ["pgdata:/var/lib/postgresql/data", "postgres-socket:/var/run/postgresql"],
        "healthcheck": {"test": ["CMD-SHELL", "pg_isready -h /var/run/postgresql -U markpost"]},
        "logging": dict(CAP, options=dict(CAP["options"])),
        "restart": "always",
    }
    postgres.update(changes)
    return {"services": {"app": {"image": "markpost:dev", "logging": {"driver": "json-file", "options": dict(CAP["options"])}}} | {"postgres": postgres}}


STANDARD = {
    "gucs": {
        "shared_buffers": "256MB", "max_connections": "50", "effective_cache_size": "1GB",
        "maintenance_work_mem": "128MB", "synchronous_commit": "off",
    },
    "image": "postgres:17-alpine",
    "log_cap": CAP,
    "healthcheck": PROBE,
}
PATH = "docker/docker-compose.test.yml"


def only(problem, fragment):
    """Assert the gate reported exactly one problem, and that it names `fragment`."""
    assert len(problem) == 1, problem
    assert fragment in problem[0], problem[0]


class CommandSettings(unittest.TestCase):
    def test_reads_the_list_form_and_the_shell_string_form(self):
        self.assertEqual(check.command_settings(["postgres", "-c", "a=1", "-c", "b=2"]), {"a": "1", "b": "2"})
        self.assertEqual(check.command_settings(["postgres -c a=1 -c b=2"]), {"a": "1", "b": "2"})

    def test_ignores_flags_that_are_not_settings(self):
        self.assertEqual(check.command_settings(["postgres", "-c", "config_file=/x", "-D", "-c"]), {"config_file": "/x"})
        self.assertEqual(check.command_settings(None), {})


class Disagreements(unittest.TestCase):
    def test_accepts_a_document_matching_the_standard(self):
        self.assertEqual(check.disagreements(PATH, compose(), STANDARD), [])

    def test_flags_a_one_character_guc_edit(self):
        doc = compose(command=[g.replace("256MB", "257MB") for g in GUCS])
        only(check.disagreements(PATH, doc, STANDARD), "shared_buffers': '257MB")

    def test_ignores_flag_order_but_not_a_missing_or_extra_guc(self):
        # GUC values agree across the family while the flags do not come in one order.
        pairs = list(zip(GUCS[1::2], GUCS[2::2]))
        reordered = GUCS[:1] + [token for pair in reversed(pairs) for token in pair]
        self.assertEqual(check.disagreements(PATH, compose(command=reordered), STANDARD), [])
        only(check.disagreements(PATH, compose(command=GUCS[:-2]), STANDARD), "differ")
        only(check.disagreements(PATH, compose(command=GUCS + ["-c", "wal_level=replica"]), STANDARD), "differ")

    def test_follows_a_retuned_standard_without_edits_to_the_gate(self):
        retuned = STANDARD | {"gucs": STANDARD["gucs"] | {"shared_buffers": "512MB"}}
        only(check.disagreements(PATH, compose(), retuned), "512MB")

    def test_flags_another_postgres_image(self):
        only(check.disagreements(PATH, compose(image="postgres:17.11-alpine"), STANDARD), "postgres:17.11-alpine")

    def test_flags_an_uncapped_or_differently_capped_long_running_service(self):
        uncapped = compose()
        del uncapped["services"]["app"]["logging"]
        only(check.disagreements(PATH, uncapped, STANDARD), "service app logs with None")
        capped = compose()
        capped["services"]["app"]["logging"]["options"]["max-size"] = "20m"
        only(check.disagreements(PATH, capped, STANDARD), "service app")

    def test_does_not_require_a_cap_on_a_one_shot(self):
        doc = compose()
        doc["services"]["migrate"] = {"image": "markpost:dev", "restart": "no"}
        self.assertEqual(check.disagreements(PATH, doc, STANDARD), [])

    def test_requires_the_socket_probe_wherever_the_socket_volume_is_mounted(self):
        doc = compose(healthcheck={"test": ["CMD-SHELL", "pg_isready -U markpost"]})
        only(check.disagreements(PATH, doc, STANDARD), "does not probe the shared socket")

    def test_does_not_require_the_socket_probe_without_the_socket_volume(self):
        doc = compose(
            volumes=["pgdata:/var/lib/postgresql/data"],
            healthcheck={"test": ["CMD-SHELL", "pg_isready -U markpost"]},
        )
        self.assertEqual(check.disagreements(PATH, doc, STANDARD), [])

    def test_exemptions_are_per_check(self):
        doc = compose(command=None)  # the quick start's shape
        self.assertEqual(check.disagreements("docker/docker-compose.yml", doc, STANDARD), [])
        doc["services"]["postgres"]["image"] = "postgres:16-alpine"
        only(check.disagreements("docker/docker-compose.yml", doc, STANDARD), "postgres:16-alpine")

    def test_a_file_without_a_postgres_service_is_reported(self):
        self.assertEqual(check.disagreements(PATH, {"services": {}}, STANDARD), ["no postgres service"])


class StaleExemptions(unittest.TestCase):
    def test_an_exemption_outlives_nothing(self):
        files = list(check.EXEMPT)
        self.assertEqual(check.stale_exemptions(files), [])
        (stale,) = check.stale_exemptions(files[:-1])
        self.assertIn(files[-1], stale)


class TheRepository(unittest.TestCase):
    """The real template: the gate must look at exactly the shape the family shares."""

    def test_the_standard_pins_what_the_gate_compares(self):
        standard = check.standard()
        self.assertEqual(
            standard["gucs"],
            {
                "shared_buffers": "256MB", "max_connections": "50", "effective_cache_size": "1GB",
                "maintenance_work_mem": "128MB", "synchronous_commit": "off",
            },
        )
        self.assertEqual(standard["image"], "postgres:17-alpine")
        self.assertEqual(standard["log_cap"], CAP)
        self.assertIn(check.SOCKET_PROBE, standard["healthcheck"])

    def test_every_compose_file_agrees_with_the_production_render(self):
        self.assertEqual(check.main(), 0)


if __name__ == "__main__":
    unittest.main()
