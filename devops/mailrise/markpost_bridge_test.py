"""Tests for markpost_bridge.py.

They run where mailrise and apprise are installed, the mailrise image:

    docker run --rm --entrypoint python \\
        -v "$PWD/devops/mailrise:/bridge:ro" -w /bridge \\
        yoryan/mailrise:latest -m unittest -v markpost_bridge_test
"""

from __future__ import annotations

import asyncio
import base64
import email.policy
import importlib
import io
import logging
import os
import tempfile
import types
import unittest
from email.message import EmailMessage as StdlibEmailMessage
from email.parser import BytesParser
from pathlib import Path
from unittest import mock

import apprise
from aiosmtpd.smtp import Envelope, Session
from mailrise.config import load_config
from mailrise.router import AppriseNotification, EmailAttachment, EmailMessage
from mailrise.smtp import AppriseHandler

BRIDGE = Path(__file__).with_name("markpost_bridge.py")
LOGGER = logging.getLogger("test")
MESSAGE = (
    b"From: Grafana <grafana-alert@bytehome.fun>\r\n"
    b"To: grafana@mailrise.xyz\r\n"
    b"Subject: Pipeline run failed\r\n"
    b"\r\n"
    b"plain body\r\n"
)
CONFIG = """
configs:
  grafana:
    urls:
      - markpost://mpk-key@markpost.lan:8089
  mixed:
    urls:
      - markpost://mpk-key@markpost.lan:8089
      - json://127.0.0.1:9/never-reached
  "*@*":
    urls:
      - json://127.0.0.1:9/never-reached
"""


def write_config(text: str, directory: str) -> str:
    path = os.path.join(directory, "mailrise.conf")
    with open(path, "w", encoding="utf-8") as file:
        file.write(text)
    return path


# The bridge reads its config as it loads, so one has to exist by then.
_directory = tempfile.TemporaryDirectory()
_config = write_config(CONFIG, _directory.name)
os.environ["MAILRISE_CONFIG"] = _config

import markpost_bridge as bridge  # noqa: E402  (the bridge reads its config as it loads)


def an_email(to: str) -> EmailMessage:
    message = StdlibEmailMessage()
    message["From"] = "Grafana <grafana-alert@bytehome.fun>"
    message["To"] = to
    message["Subject"] = "Pipeline run failed"
    message.set_content("plain body")
    return EmailMessage(
        email_message=message,
        subject="Pipeline run failed",
        from_="grafana-alert@bytehome.fun",
        to=[to],
        body="plain body",
        body_format=apprise.NotifyFormat.TEXT,
        attachments=[EmailAttachment(b"\x89PNG logo", "logo.png")],
    )


class Reply:
    """What markpost answers a post request with."""

    def __init__(self, status_code: int) -> None:
        self.status_code = status_code

    def raise_for_status(self) -> None:
        if self.status_code >= 400:
            raise bridge.requests.HTTPError(f"{self.status_code} Server Error")

    def json(self) -> dict:
        return {"id": "p-abc"}


def notifications(router, to: str) -> list[AppriseNotification]:
    async def collect():
        return [n async for n in router.email_to_apprise(LOGGER, an_email(to), None)]

    return asyncio.run(collect())


class SplitConfigTest(unittest.TestCase):
    def test_separates_the_markpost_urls_and_keeps_the_rest(self):
        markpost, rest = bridge.split_config({
            "urls": ["markpost://mpk-1@markpost.cc", "json://localhost:1/ok"],
            "to": "ops@example.com",
        })
        self.assertEqual(markpost, ["markpost://mpk-1@markpost.cc"])
        self.assertEqual(rest, {"urls": ["json://localhost:1/ok"], "to": "ops@example.com"})

    def test_a_single_url_written_as_a_string(self):
        self.assertEqual(
            bridge.split_config({"urls": "markpost://mpk-1@markpost.cc"}),
            (["markpost://mpk-1@markpost.cc"], {}),
        )

    def test_nothing_changes_without_a_markpost_url(self):
        config = {"urls": ["json://localhost"], "tag": "alert"}
        self.assertEqual(bridge.split_config(config), ([], config))


class MarkpostAddressTest(unittest.TestCase):
    def test_addresses(self):
        for url, want in [
            ("markpost://mpk-1@markpost.cc", "https://markpost.cc/mpk-1"),
            ("markpost://mpk-1@markpost.cc:443", "https://markpost.cc/mpk-1"),
            ("markpost://mpk-1@192.168.5.200:8089", "http://192.168.5.200:8089/mpk-1"),
            ("markpost://mpk-1@192.168.5.200:8089?scheme=https", "https://192.168.5.200:8089/mpk-1"),
            ("markpost://mpk-1@markpost.lan?scheme=http", "http://markpost.lan/mpk-1"),
            ("markpost://mpk-1@[fd00::5]:8089", "http://[fd00::5]:8089/mpk-1"),
            ("markpost://mpk%2F1@markpost.cc", "https://markpost.cc/mpk%2F1"),
        ]:
            with self.subTest(url=url):
                self.assertEqual(bridge.markpost_address(url), want)

    def test_rejects_what_names_no_post(self):
        for url in ["markpost://markpost.cc", "markpost://mpk-1@markpost.cc?scheme=ftp"]:
            with self.subTest(url=url), self.assertRaises(ValueError):
                bridge.markpost_address(url)


class NotifyTypeNameTest(unittest.TestCase):
    def test_the_four_types_pass_by_name(self):
        for level in ("info", "success", "warning", "failure"):
            with self.subTest(level=level):
                self.assertEqual(bridge.notify_type_name(apprise.NotifyType(level)), level)

    def test_anything_else_is_info(self):
        self.assertEqual(bridge.notify_type_name(None), "info")
        self.assertEqual(bridge.notify_type_name("critical"), "info")


class MarkpostRouterTest(unittest.TestCase):
    def setUp(self):
        self.router = bridge.load_router(LOGGER, {
            "grafana": {"urls": ["markpost://mpk-key@markpost.lan:8089"]},
            "mixed": {"urls": ["markpost://mpk-key@markpost.lan:8089", "json://127.0.0.1:9/x"]},
            "*@*": {"urls": ["json://127.0.0.1:9/x"]},
        })

    def test_a_recipient_with_only_a_markpost_url_yields_the_message(self):
        sent = notifications(self.router, "grafana@mailrise.xyz")
        self.assertEqual(len(sent), 1)
        self.assertEqual(sent[0].config, "urls:\n- markpost://mpk-key@markpost.lan:8089\n")
        self.assertEqual(
            [a.filename for a in sent[0].attachments], ["logo.png", bridge.MESSAGE_ATTACHMENT])
        self.assertEqual(sent[0].attachments[-1].data,
                         an_email("grafana@mailrise.xyz").email_message.as_bytes())

    def test_the_other_urls_of_the_same_recipient_are_notified_without_the_message(self):
        plain, markpost = notifications(self.router, "mixed@mailrise.xyz")
        self.assertEqual(plain.config, "urls:\n- json://127.0.0.1:9/x\n")
        self.assertEqual([a.filename for a in plain.attachments], ["logo.png"])
        self.assertIn("markpost://", markpost.config)
        self.assertEqual(markpost.attachments[-1].filename, bridge.MESSAGE_ATTACHMENT)

    def test_the_notify_type_of_the_address_is_kept(self):
        sent = notifications(self.router, "grafana.failure@mailrise.xyz")
        self.assertEqual(sent[0].notify_type, apprise.NotifyType.FAILURE)

    def test_a_recipient_without_a_markpost_url_is_notified_as_before(self):
        sent = notifications(self.router, "anyone@other.org")
        self.assertEqual(len(sent), 1)
        self.assertEqual(sent[0].config, "urls:\n- json://127.0.0.1:9/x\n")
        self.assertEqual([a.filename for a in sent[0].attachments], ["logo.png"])


class LoadRouterTest(unittest.TestCase):
    def test_an_unreadable_markpost_address_fails_the_load(self):
        with self.assertLogs(LOGGER, level="CRITICAL"), self.assertRaises(SystemExit):
            bridge.load_router(LOGGER, {"grafana": {"urls": ["markpost://markpost.cc"]}})


class SendToMarkpostTest(unittest.TestCase):
    def attachment(self, data: bytes = MESSAGE):
        with tempfile.NamedTemporaryFile(delete=False) as file:
            file.write(data)
        self.addCleanup(os.remove, file.name)
        return [types.SimpleNamespace(name=bridge.MESSAGE_ATTACHMENT, path=file.name)]

    def meta(self, url: str) -> dict:
        return {"url": url}

    def test_posts_the_message_as_an_email_post(self):
        with mock.patch.object(bridge.requests, "post", return_value=Reply(201)) as post:
            sent = bridge.send_to_markpost(
                body="plain body", title="Pipeline run failed",
                notify_type=apprise.NotifyType.FAILURE, meta=self.meta(
                    "markpost://mpk-key@192.168.5.200:8089"),
                attach=self.attachment(),
            )
        self.assertTrue(sent)
        address = post.call_args.args[0]
        self.assertEqual(address, "http://192.168.5.200:8089/mpk-key")
        payload = post.call_args.kwargs["json"]
        self.assertEqual(
            payload,
            {"kind": "email", "raw": base64.b64encode(MESSAGE).decode(), "notify_type": "failure"},
        )

    def test_a_refusal_is_a_failed_notification(self):
        with mock.patch.object(bridge.requests, "post", return_value=Reply(500)), \
                self.assertLogs(bridge._logger, level="ERROR"):
                sent = bridge.send_to_markpost(
                    body="", title="", notify_type="info",
                    meta=self.meta("markpost://mpk-key@markpost.cc"), attach=self.attachment(),
                )
        self.assertFalse(sent)

    def test_a_notification_without_the_message_fails(self):
        with mock.patch.object(bridge.requests, "post") as post, \
                self.assertLogs(bridge._logger, level="ERROR"):
            sent = bridge.send_to_markpost(
                body="", title="", notify_type="info",
                meta=self.meta("markpost://mpk-key@markpost.cc"), attach=None,
            )
        self.assertFalse(sent)
        post.assert_not_called()


class ThroughMailriseTest(unittest.TestCase):
    """The bridge as mailrise loads it: an SMTP message comes in and a markpost
    post goes out."""

    def setUp(self):
        self.config = f"""
import_code: "{BRIDGE}"
configs:
  grafana:
    urls:
      - markpost://mpk-key@markpost.lan:8089
  "*@*":
    urls:
      - json://127.0.0.1:9/never-reached
"""
        self.posts = []

    def accept(self, address, json, timeout):
        self.posts.append((address, json))
        return Reply(201)

    def deliver(self, to: str, post) -> str:
        message = StdlibEmailMessage()
        message["From"] = "Grafana <grafana-alert@bytehome.fun>"
        message["To"] = to
        message["Subject"] = "Pipeline run failed"
        message.set_content("plain body")
        message.add_alternative(
            "<html><body><table><tr><td>Failed</td></tr></table></body></html>", subtype="html")
        message.add_attachment(b"\x89PNG logo", maintype="image", subtype="png", filename="logo.png")
        envelope = Envelope()
        envelope.rcpt_tos = [to]
        envelope.content = message.as_bytes()

        async def handle() -> str:
            handler = AppriseHandler(config=load_config(LOGGER, io.StringIO(self.config)))
            with mock.patch.object(bridge.requests, "post", side_effect=post):
                return await handler.handle_DATA(None, Session(asyncio.get_running_loop()), envelope)

        return asyncio.run(handle())

    def test_a_routed_message_is_stored_and_accepted(self):
        reply = self.deliver("grafana@mailrise.xyz", post=self.accept)
        self.assertEqual(reply, "250 OK")
        self.assertEqual(len(self.posts), 1)
        address, payload = self.posts[0]
        self.assertEqual(address, "http://markpost.lan:8089/mpk-key")
        self.assertEqual((payload["kind"], payload["notify_type"]), ("email", "info"))
        stored = BytesParser(policy=email.policy.default).parsebytes(
            base64.b64decode(payload["raw"]))
        self.assertEqual(stored["Subject"], "Pipeline run failed")
        self.assertEqual(stored["From"], "Grafana <grafana-alert@bytehome.fun>")
        self.assertEqual(stored["To"], "grafana@mailrise.xyz")
        self.assertEqual(
            [(part.get_content_type(), part.get_filename())
             for part in stored.walk() if not part.is_multipart()],
            [("text/plain", None), ("text/html", None), ("image/png", "logo.png")],
        )

    def test_the_notify_type_of_the_address_is_sent_along(self):
        self.deliver("grafana.failure@mailrise.xyz", post=self.accept)
        self.assertEqual(self.posts[0][1]["notify_type"], "failure")

    def test_a_refused_message_is_a_temporary_failure(self):
        with self.assertLogs(bridge._logger, level="ERROR"):
            reply = self.deliver("grafana@mailrise.xyz", post=lambda *a, **kw: Reply(500))
        self.assertEqual(reply, "450 failed to send notification")


class LoadAtImportTest(unittest.TestCase):
    def test_an_unreadable_markpost_address_stops_mailrise_at_startup(self):
        with tempfile.TemporaryDirectory() as directory:
            os.environ["MAILRISE_CONFIG"] = write_config(
                'configs:\n  grafana:\n    urls:\n      - markpost://markpost.cc\n', directory)
            try:
                with self.assertLogs("mailrise", level="CRITICAL"), self.assertRaises(SystemExit):
                    importlib.reload(bridge)
            finally:
                os.environ["MAILRISE_CONFIG"] = _config
                importlib.reload(bridge)
        self.assertIsInstance(bridge.router, bridge.MarkpostRouter)
        self.assertIsNone(bridge.authenticator)


if __name__ == "__main__":
    unittest.main()
