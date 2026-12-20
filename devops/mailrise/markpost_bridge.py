"""Hand the mailrise recipients that name a markpost URL to markpost.

mailrise loads this file through its ``import_code`` setting and looks for two
module attributes. ``router`` replaces mailrise's YAML router with that same
router, extended: an Apprise URL of the form ``markpost://<post-key>@<host>``
hands the message to markpost instead of notifying, and the other URLs
configured for the same recipient are notified as before. ``authenticator`` is
None, which keeps mailrise's own SMTP authentication settings.

The message becomes an email post through the API every post arrives on:
``POST /<post-key>`` with ``{"kind": "email", "raw": <message, base64>,
"notify_type": <info|success|warning|failure>}``. markpost stores it, renders
its page and sends the Feishu card; mailrise then answers the sender 250.
"""

from __future__ import annotations

import base64
import logging
import os
import typing as typ
from functools import partial
from logging import Logger
from urllib.parse import parse_qs, quote, unquote, urlsplit

import requests
import yaml
from apprise.decorators import notify
from mailrise.config import ConfigFileLoader
from mailrise.router import AppriseNotification, EmailAttachment, EmailMessage
from mailrise.simple_router import SimpleRouter, load_from_yaml

SCHEMA = "markpost"
# The message reaches the markpost plugin as an attachment, named so the
# plugin can tell it from what the sender attached.
MESSAGE_ATTACHMENT = "message.eml"
NOTIFY_TYPES = ("info", "success", "warning", "failure")
REQUEST_TIMEOUT = 30

_logger = logging.getLogger(SCHEMA)


def is_markpost_url(url: typ.Any) -> bool:
    return isinstance(url, str) and urlsplit(url).scheme.lower() == SCHEMA


def split_config(config: dict[str, typ.Any]) -> tuple[list[str], dict[str, typ.Any]]:
    """Separate the markpost URLs of an Apprise configuration from the rest."""
    urls = config.get("urls", [])
    if isinstance(urls, str):
        urls = [urls]
    rest = {key: value for key, value in config.items() if key != "urls"}
    if others := [url for url in urls if not is_markpost_url(url)]:
        rest["urls"] = others
    return [url for url in urls if is_markpost_url(url)], rest


def markpost_address(url: str) -> str:
    """The markpost API URL that a markpost:// Apprise URL stands for.

    HTTPS, unless the address names a port other than 443:
    ``markpost://<post-key>@markpost.cc`` is the public instance and
    ``markpost://<post-key>@192.168.5.200:8089`` one on the LAN. A
    ``?scheme=http`` or ``?scheme=https`` query says which it is.
    """
    parts = urlsplit(url)
    post_key = unquote(parts.username or "")
    if not parts.hostname or not post_key:
        raise ValueError(f"{url!r} is not markpost://<post-key>@<host>")
    schemes = parse_qs(parts.query).get("scheme", [])
    if schemes and schemes[0].lower() not in ("http", "https"):
        raise ValueError(f"{url!r}: the scheme is neither http nor https")
    port = parts.port
    scheme = schemes[0].lower() if schemes else ("https" if port in (None, 443) else "http")
    host = f"[{parts.hostname}]" if ":" in parts.hostname else parts.hostname
    if port is not None and (scheme, port) not in (("https", 443), ("http", 80)):
        host = f"{host}:{port}"
    return f"{scheme}://{host}/{quote(post_key, safe='')}"


def notify_type_name(notify_type: typ.Any) -> str:
    """The name markpost knows a notification type by."""
    name = str(getattr(notify_type, "value", notify_type))
    return name if name in NOTIFY_TYPES else NOTIFY_TYPES[0]


def message_bytes(attach: typ.Any) -> bytes:
    """The message a notification carries as its markpost attachment."""
    for asset in attach or ():
        if asset.name == MESSAGE_ATTACHMENT:
            with open(asset.path, "rb") as file:
                return file.read()
    raise LookupError(f"the notification carries no {MESSAGE_ATTACHMENT}")


class MarkpostRouter(SimpleRouter):
    """mailrise's YAML router, with the markpost URLs taken out of what it
    notifies. A markpost URL is notified too, but with only the message for a
    body, and with the whole message attached."""

    async def email_to_apprise(
        self, logger: Logger, email: EmailMessage, auth_data: typ.Any, **kwargs
    ) -> typ.AsyncGenerator[AppriseNotification, None]:
        async for notification in super().email_to_apprise(logger, email, auth_data, **kwargs):
            markpost_urls, rest = split_config(yaml.safe_load(notification.config))
            if rest:
                yield notification._replace(config=yaml.safe_dump(rest))
            if markpost_urls:
                yield notification._replace(
                    config=yaml.safe_dump({"urls": markpost_urls}),
                    attachments=notification.attachments
                    + [EmailAttachment(email.email_message.as_bytes(), MESSAGE_ATTACHMENT)],
                )


def load_router(logger: Logger, configs_node: dict[str, typ.Any]) -> MarkpostRouter:
    """Load the configs node as mailrise itself would, once every markpost
    address in it has proved readable."""
    simple = load_from_yaml(logger, configs_node)
    for _, sender in simple.senders:
        markpost_urls, _ = split_config(yaml.safe_load(sender.config_yaml))
        for url in markpost_urls:
            try:
                markpost_address(url)
            except ValueError as exc:
                logger.critical("Invalid markpost address: %s", exc)
                raise SystemExit(1) from exc
    return MarkpostRouter(senders=simple.senders)


@notify(on=f"{SCHEMA}://", name=SCHEMA)
def send_to_markpost(
    body: str, title: str, notify_type: typ.Any, meta: dict[str, typ.Any] = None,
    attach: typ.Any = None, **kwargs: typ.Any
) -> bool:
    """Store the message of a markpost:// notification as an email post."""
    try:
        response = requests.post(
            markpost_address(meta["url"]),
            json={
                "kind": "email",
                "raw": base64.b64encode(message_bytes(attach)).decode("ascii"),
                "notify_type": notify_type_name(notify_type),
            },
            timeout=REQUEST_TIMEOUT,
        )
        response.raise_for_status()
    except Exception as exc:  # apprise reports a plugin's failure only as False
        _logger.error("Markpost did not take the message: %s", exc)
        return False
    _logger.info("Markpost stored the message as post %s", response.json().get("id"))
    return True


def _load() -> MarkpostRouter:
    """The router for the config file mailrise was started with.

    mailrise hands an imported router no configuration, so the file is read
    here from where the mailrise image keeps it.
    """
    path = os.environ.get("MAILRISE_CONFIG", "/etc/mailrise.conf")
    logger = logging.getLogger("mailrise")
    with open(path, encoding="utf-8") as file:
        config = yaml.load(file, Loader=partial(ConfigFileLoader, logger=logger))
    if not isinstance(config, dict):
        logger.critical("YAML root node is not a mapping")
        raise SystemExit(1)
    return load_router(logger, config.get("configs", {}))


router = _load()

authenticator = None
