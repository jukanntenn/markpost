# RFC: Email posts

Status: implemented

English | [中文](2026-12-20-email-posts.zh.md)

## Problem

Machine mail — Grafana alerts, CI results, backup reports — reaches Feishu through mailrise, an SMTP-to-apprise gateway. apprise's Feishu plugin converts an HTML message to plain text and sends it as a text message, so a table-based alert arrives as a wall of blank lines. Plain-text mail reads well on the same path and must keep using it. markpost already turns a Markdown document into a rendered page and a Feishu card that links to it, but it had no way to take an email message, and mailrise and apprise are third-party software the deployment does not fork.

## Decision

An email message becomes a post of a second kind. [`posts.kind`](../../../../specs/backend/database-schema.md) is `markdown` — the default, and what every existing row is — or `email`; an email post keeps its message and the header fields its page shows in a 1:1 `post_emails` row, and its subject and plain-text excerpt in `posts.title` and `posts.body`, so lists, search, keyword filters, retention, deletion and the delivery queue treat it like any other post. [The email posts spec](../../../../specs/backend/email-posts.md) is the current-state reference; the paragraphs below record what that spec would not re-derive on its own.

**Ingest reuses the post route.** `POST /:post_key` reads a `kind` field first: a request without it, with `null`, or with `markdown`, is bound and validated as before; `email` binds a base64 RFC 5322 message in `raw` and an optional `notify_type`. There is no second route, key or rate limiter to configure, and a caller that predates kinds is unaffected — the differential test in `backend/internal/api/rest/v1/post_email_test.go` runs seventeen request shapes through the handler and through a copy of the binding that preceded kinds, and requires identical responses.

**The message is parsed where it is shown, not where it arrives.** Ingest reads only the header fields and the excerpt. The page parses the stored message on every render-cache miss, behind the same cache and singleflight as a Markdown post, so a sanitizer fix reaches already-stored messages at their next miss, and the ETag — the hash of every field the page shows — changes with it.

**The message is shown inside a sandboxed frame.** `golang.org/x/net/html` rebuilds the HTML part as a tree and `bluemonday` sanitizes it under a policy derived from the post policy: inline CSS with validated values, class attributes and the presentational attributes of table layouts are admitted; scripts, frames, forms and vendor-prefixed Outlook declarations are not. `<style>` blocks move to the frame document's head, `cid:` images become data URIs within fixed budgets, and links without a scheme are dropped. The frame has no `allow-scripts`, its document carries its own Content-Security-Policy, and the page script does no more than size the frame. MIME, tree and allowlist each rest on a maintained library — `enmime/v2`, `x/net/html`, `bluemonday` — with no hand-written parser.

**The Feishu card is an email notification.** An email post's card shows the subject as its title, the sender as its subtitle, the excerpt as plain text capped at five lines, the recipient on a notation line, and a header coloured by `notify_type`. Every string taken from the message is `plain_text`, because `lark_md` would read markup out of it. The Markdown post's card is byte-for-byte what it was.

**mailrise hands the message over through its own extension points.** [`devops/mailrise/markpost_bridge.py`](../../../../devops/mailrise/markpost_bridge.py) is what mailrise's `import_code` loads: it subclasses the built-in `SimpleRouter`, takes the markpost URL out of a recipient's Apprise configuration, and attaches the message to a notification addressed to an apprise plugin registered with `@notify(on="markpost://")`. That plugin posts the message to markpost and reports the result, so an SMTP sender sees `250`, or a `450` it retries. Recipients without a markpost URL are notified exactly as before. Neither mailrise nor apprise is modified. Deployment is the procedure in [the email notifications guide](../../../../docs/email-notifications.md).

## Alternatives considered

**A dedicated ingest route, `POST /api/v1/emails`.** The proof of concept used one. It adds a second surface with its own key and rate limiter for what is the same act — creating a post — while the post route already carries a kind field. Reusing that route costs a two-step body read and buys one contract.

**Converting the message to Markdown and storing a normal post.** Table layouts, inline styles, colors and `cid:` images are what make an alert readable, and none of them survives conversion. The excerpt is enough for lists and search, the only places the full message never shows.

**Rendering the message in the page itself.** Email stylesheets target `body` and redefine element styles; in the page they would restyle the markpost shell, and the shell's script would share a document with sender-supplied markup. The sandboxed frame costs one asset and a sizing script, and gives the message a document of its own under a tighter policy.

**A hand-written MIME reader and HTML sanitizer.** Fewer dependencies, in the two places where a mistake is stored XSS or a parser differential. `enmime`, `x/net/html` and `bluemonday` are maintained and tested for exactly this.

**Emails as their own entity beside posts.** Lists, search, keyword filters, retention pruning, deletion with cache invalidation and the delivery queue all operate on posts. A second entity would duplicate each of them or bolt emails on with special cases; a kind field keeps one lifecycle.

**Storing sanitized HTML at ingest.** No parser on the read path, but a sanitizer fix would never reach a stored message without a backfill. Parsing on a cache miss is one parse per miss on an immutable row.

**A separate `markposts://` schema for HTTPS.** The apprise convention (`json://` / `jsons://`), but every markpost address would need two spellings and the LAN instance would still be the odd one out. One schema with a port rule — HTTPS unless a port other than 443 is named, overridable with `?scheme=` — gives each of the three deployments one form.

**pytest for the bridge.** The bridge runs only inside the mailrise image, which ships Python's standard library and apprise, and the repository's own Python tests are `unittest`. `unittest` runs there with nothing installed.

## Consequences

HTML mail that was unreadable in Feishu opens as a rendered page with a card linking to it, and plain-text mail is untouched on the direct path. mailrise and apprise upgrade by pulling their images. One route, one key and one post lifecycle serve both kinds.

What that costs: every relayed message gets a public, unlisted page, so only mail that a link holder may read belongs behind a markpost recipient; the stored message adds up to `[post] email_max_bytes` (10 MiB by default) per post, compressed, and leaves with the post under retention and deletion; `enmime/v2` brings thirteen indirect modules; the email policy's 213 CSS properties are pinned to bluemonday v1.0.27 and are re-checked when it is upgraded; and the bridge reaches into mailrise's `SimpleRouter`, `AppriseNotification` and `ConfigFileLoader`, so it is tested against the digest-pinned mailrise image rather than in this repository's CI.

Known limits: markup nested beyond the HTML parser's 512 open elements falls back to the text part; attachments are listed, not served one by one — the original `.eml` is; Outlook's `mso-` conditional declarations are dropped; and the card's colour comes from the recipient address's notify type, not from the message, so a firing and a resolved alert with the same address share a colour — reading the state out of the body is deferred.
