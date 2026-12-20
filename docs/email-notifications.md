# Email Notifications

English | [中文](email-notifications.zh.md)

markpost turns a machine email — a Grafana alert, a CI result, a backup report — into a rendered page and a Feishu card that links to it. mailrise hands the message over: a recipient whose mailrise configuration names a markpost address is relayed to markpost, and every other recipient keeps its direct apprise notification. This guide covers wiring mailrise to markpost, the markpost address, verification and troubleshooting. What markpost does with the message is specified in [the email posts spec](../specs/backend/email-posts.md); why it does it that way is in [the email posts RFC](../.agents/rfcs/implemented/feature/2026-12-20-email-posts.md).

## Before routing a recipient to markpost

- **The page is public.** An email post is served at its unlisted URL to anyone who has it, like every markpost post. Route only mail that a link holder may read.
- **The Feishu card comes from the post owner's delivery channels.** The Post Key in the markpost address decides which user owns the post; that user's enabled channels receive the card, and a channel's keyword filter is matched against the subject.
- **The markpost instance must include email posts.** An instance without them rejects the request and mailrise answers the sender `450` on every retry.

## The markpost address

The address is the Apprise URL `markpost://<post-key>@<host>[:<port>]`, where `<post-key>` is the user's Post Key from the dashboard and `<host>` is the markpost instance's public URL without its scheme.

| Instance   | Address                                           | Why                                    |
| ---------- | ------------------------------------------------- | -------------------------------------- |
| dev        | `markpost://<post-key>@192.168.5.200:8089`        | A port other than 443 means plain HTTP |
| staging    | `markpost://<post-key>@markpost.lan.bytehome.fun` | No port means HTTPS                    |
| production | `markpost://<post-key>@markpost.cc`               | No port means HTTPS                    |

A `?scheme=http` or `?scheme=https` query overrides the port rule, for an instance served over HTTPS on another port or over HTTP on 443. The environments are described in [the deployment guide](deployment.md).

## Wire mailrise

mailrise loads the bridge through `import_code`, one of its own extension points, and is not modified. The bridge is [`devops/mailrise/markpost_bridge.py`](../devops/mailrise/markpost_bridge.py) in this repository; it is tested against the mailrise image below, so run that image by digest.

1. Put `markpost_bridge.py` where the mailrise container can read it, beside `mailrise.conf`.

   ```yaml
   services:
     mailrise:
       image: yoryan/mailrise:latest@sha256:0b8b1ce3447c83b625c9e8896cd9c3db0205590f92ce4d4adaae69729830f52b
       volumes:
         - ./mailrise.conf:/etc/mailrise.conf:ro
         - ./markpost_bridge.py:/etc/mailrise/markpost_bridge.py:ro
       ports:
         - "8025:8025"
   ```

2. Load the bridge and name a markpost address under each recipient to relay.

   ```yaml
   import_code: "/etc/mailrise/markpost_bridge.py"
   configs:
     grafana:
       urls:
         - markpost://mpk-REPLACE-WITH-POST-KEY@192.168.5.200:8089
     "*@*":
       urls:
         - <the Apprise URL of the direct notification>
   ```

   The recipient keys are mailrise's own address rules: `grafana` matches `grafana@mailrise.xyz`, and the suffix of the local part still decides the notify type — `grafana.failure@…` arrives as `failure`. A recipient may list a markpost address and other URLs together; the other URLs still get the direct notification.

3. Restart mailrise. It logs `Discovered a custom router` and then `Loaded configuration with <n> recipient(s)`; an address it cannot read stops it at startup with `Invalid markpost address`.

## Verify

Run the bridge's tests in the mailrise image, from the repository root:

```bash
docker run --rm --entrypoint python \
  -v "$PWD/devops/mailrise:/bridge:ro" -w /bridge \
  yoryan/mailrise:latest@sha256:0b8b1ce3447c83b625c9e8896cd9c3db0205590f92ce4d4adaae69729830f52b \
  -m unittest -v markpost_bridge_test
```

Send a message through mailrise to a relayed recipient; `send_message` raises on any reply but `250`:

```python
import smtplib
from email.message import EmailMessage

message = EmailMessage()
message["From"] = "Grafana <grafana-alert@example.com>"
message["To"] = "grafana.failure@mailrise.xyz"
message["Subject"] = "[FIRING] Disk almost full"
message.set_content("Disk usage is above 90%.")
message.add_alternative(
    "<html><body><table><tr><td>Disk usage is above <b>90%</b>.</td></tr></table></body></html>",
    subtype="html",
)
with smtplib.SMTP("mailrise.example.com", 8025, timeout=30) as smtp:
    smtp.send_message(message)
```

Then check each hop:

1. mailrise logs `Markpost stored the message as post <qid>` and the sender gets `250 OK`.
2. The dashboard's posts list shows the post with an `Email` badge and the sender; its page shows the table rendered and the message's attachments listed.
3. Feishu receives a card with the subject as its title, the sender as its subtitle and a red header (the `.failure` suffix), linking to the page.

## Troubleshooting

| Symptom                                               | Cause                                                                                          | Fix                                                                                       |
| ----------------------------------------------------- | ---------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------- |
| mailrise exits at startup: `Invalid markpost address` | The URL names no Post Key, no host, or a scheme other than `http` or `https`                   | Correct the address in `mailrise.conf`                                                    |
| The sender gets `450 failed to send notification`     | markpost refused or did not answer: wrong Post Key, a message over the size limit, no response | Read the reason in mailrise's `Markpost did not take the message` line and markpost's log |
| The message arrived, but no Feishu card               | The Post Key's user has no enabled channel, or a keyword filter excluded the subject           | Add or enable a channel, or adjust its filter                                             |
| A second test message does not appear                 | It carried the same `Message-ID` as the first and was recognized as a re-delivery              | Send a new message; a mail client sets a fresh `Message-ID` each time                     |
| The card's colour does not match the alert            | The colour follows the notify type in the recipient address, not the message                   | Use the `.info`, `.success`, `.warning` or `.failure` suffix on the recipient             |
| The page shows the text part instead of the HTML      | The HTML part was empty after sanitization, or nested beyond what the parser opens             | Inspect the message with `?format=raw`; simplify the template                             |
