#!/usr/bin/env python3
"""Unit tests for the Caddyfile gates in scripts/check_caddyfiles.py (stdlib unittest).

Hermetic: the cases cover the parts that decide a verdict without caddy — the
wrapper grammar, the routing sweep and the version pin. The gates that run
caddy (fmt, validate, equivalence) need docker and the pinned image, so their
evidence is a run of the gates themselves.
"""

from __future__ import annotations

import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).parent))

import check_caddyfiles as gates  # noqa: E402  (imports SCRIPT's module)

PURE = """\
# a comment
{
	auto_https off
}

import core

localhost:2053, app:2053 {
	tls internal # trailing comment

	import markpost_site backend markpost_static
}
"""


def wrapper(site_body: str, *, globals_block: str = "", import_line: str = "import core") -> str:
    return f"{globals_block}\n\n{import_line}\n\n:2053 {{\n{site_body}\n}}\n"


class CaddyVersion(unittest.TestCase):
    def test_reads_the_dockerfile_pin_without_its_v(self):
        dockerfile = "FROM alpine:3.21\nARG TARGETARCH\nARG CADDY_VERSION=v2.9.1\nRUN apk add caddy\n"
        self.assertEqual(gates.caddy_version(dockerfile), "2.9.1")

    def test_missing_pin_is_unavailable(self):
        with self.assertRaises(gates.Unavailable):
            gates.caddy_version("FROM alpine:3.21\n")


class WrapperGrammar(unittest.TestCase):
    def test_accepts_the_wrapper_shapes_in_the_tree(self):
        self.assertEqual(gates.wrapper_violations(PURE), [])
        self.assertEqual(gates.wrapper_violations(wrapper("\timport markpost_site backend_xff markpost_static_cdn")), [])
        self.assertEqual(
            gates.wrapper_violations(
                wrapper("\timport markpost_site backend markpost_static", globals_block="{\n\tauto_https off\n}")
            ),
            [],
        )

    def test_rejects_a_routing_directive_in_the_site_block(self):
        problems = gates.wrapper_violations(wrapper("\treverse_proxy 127.0.0.1:7330"))
        self.assertEqual(len(problems), 1)
        self.assertIn("reverse_proxy", problems[0])

    def test_rejects_a_response_header_in_the_site_block(self):
        problems = gates.wrapper_violations(wrapper('\theader X-Frame-Options "DENY"'))
        self.assertEqual(len(problems), 1)
        self.assertIn("header", problems[0])

    def test_rejects_a_block_nested_in_the_site_block_through_its_opening_line(self):
        problems = gates.wrapper_violations(wrapper("\ttls {\n\t\tprotocols tls1.3\n\t}"))
        self.assertEqual(problems, [f"line 6: blocks inside the site block belong in {gates.CORE}"])

    def test_accepts_a_nested_block_inside_the_global_options(self):
        globals_block = "{\n\tauto_https off\n\n\tlog {\n\t\toutput file /var/log/caddy.log\n\t}\n}\n"
        text = wrapper("\timport markpost_site backend markpost_static", globals_block=globals_block)
        self.assertEqual(gates.wrapper_violations(text), [])

    def test_rejects_a_site_address_without_an_opening_brace(self):
        text = "import core\n\n:2053\n\timport markpost_site backend markpost_static\n}\n"
        self.assertEqual(gates.wrapper_violations(text), ["line 3: expected a site address ending with `{`"])

    def test_rejects_a_snippet_definition(self):
        text = "(extra) {\n\treverse_proxy 127.0.0.1:7330\n}\n\n" + wrapper("\timport markpost_site backend markpost_static")
        problems = gates.wrapper_violations(text)
        self.assertEqual(problems, [f"line 1: snippet definitions belong in {gates.CORE}"])

    def test_rejects_any_top_level_import_but_core(self):
        problems = gates.wrapper_violations(
            wrapper("\timport markpost_site backend markpost_static", import_line="import extra-routes")
        )
        self.assertEqual(problems, ["line 3: a top-level import is `import core`"])

    def test_rejects_a_missing_site_block(self):
        self.assertEqual(gates.wrapper_violations("{\n\tauto_https off\n}\n\nimport core\n"), ["no site block"])
        self.assertEqual(gates.wrapper_violations(""), ["the file is empty"])

    def test_rejects_a_second_site_block_and_trailing_content(self):
        problems = gates.wrapper_violations(PURE + "\n:2054 {\n\timport markpost_site backend markpost_static\n}\n")
        self.assertEqual(problems, ["line 14: a wrapper holds exactly one site block"])

    def test_rejects_an_unterminated_block(self):
        self.assertEqual(
            gates.wrapper_violations("{\n\tauto_https off\n\nimport core\n"),
            ["line 1: unterminated global options block"],
        )
        self.assertEqual(
            gates.wrapper_violations("import core\n\n:2053 {\n\timport markpost_site backend markpost_static\n"),
            ["after line 4: unterminated site block"],
        )


class RoutingSweep(unittest.TestCase):
    def test_flags_a_line_starting_with_a_routing_directive(self):
        text = "# reverse_proxy in a comment\nreverse_proxy 127.0.0.1:7330\n\thandle /api/* {\nheader {\nlog_dir = \"x\"\nreverse_proxy_extra = 1\nroute:\nimport reverse_proxy\n"
        self.assertEqual(gates.routing_directive_lines(text), [(2, "reverse_proxy"), (3, "handle"), (4, "header")])

    def test_sweeps_the_places_caddyfile_syntax_lives_and_exempts_the_two_routing_homes(self):
        self.assertTrue(gates.carries_caddyfile_syntax("docker/Caddyfile.local"))
        self.assertTrue(gates.carries_caddyfile_syntax("docker/caddy/anything"))
        self.assertTrue(gates.carries_caddyfile_syntax("e2e/site.caddy"))
        self.assertTrue(gates.carries_caddyfile_syntax("devops/ansible/templates/config.toml.j2"))
        self.assertTrue(gates.carries_caddyfile_syntax("docker/Dockerfile"))
        self.assertFalse(gates.carries_caddyfile_syntax("docs/deployment.md"))
        self.assertFalse(gates.carries_caddyfile_syntax("scripts/check-ansible-templates.py"))

    def sweep_tree(self) -> list[str]:
        files = {
            gates.CORE: "handle /api/v1/* {\n\treverse_proxy 127.0.0.1:7330\n}\n",
            gates.GATEWAY_BLOCK: "{{ gateway_host }} {\n\treverse_proxy 127.0.0.1:{{ host_port }}\n}\n",
            "docker/Caddyfile": PURE,
            "e2e/site.caddy": "route {\n\trewrite /a /b\n}\n",
            "scripts/notes.md": "reverse_proxy in prose\n",
            "scripts/tool.py": "root = Path(__file__)\n",
            "e2e/fixture.j2": "\x00reverse_proxy 127.0.0.1:7330\n",
        }
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for path, text in files.items():
                (root / path).parent.mkdir(parents=True, exist_ok=True)
                (root / path).write_text(text)
            return gates.sweep(root, sorted(files))

    def test_reports_each_hit_outside_the_core_and_the_gateway_block(self):
        self.assertEqual(
            self.sweep_tree(),
            [
                f"e2e/site.caddy:1: `route` routes traffic; routing lives in {gates.CORE}",
                f"e2e/site.caddy:2: `rewrite` routes traffic; routing lives in {gates.CORE}",
            ],
        )


if __name__ == "__main__":
    unittest.main()
