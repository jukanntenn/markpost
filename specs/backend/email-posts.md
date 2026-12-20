# Email Posts

English | [中文](email-posts.zh.md)

This document specifies email posts: posts that markpost creates from an RFC 5322 message instead of a Markdown document. It covers the data model, the ingest contract, the rendering pipeline, the page, the Feishu card and the limits. Why the design is what it is lives in [the email posts RFC](../../.agents/rfcs/implemented/feature/2026-12-20-email-posts.md); wiring mailrise to markpost is [the email notifications guide](../../docs/email-notifications.md).

## Model

An email post is a row in `posts` with `kind = email`, plus exactly one row in `post_emails` (migration `000012_email_posts`; models in `backend/internal/domain/post/`). What every post needs stays on `posts`, so lists, search, keyword filters, retention pruning, deletion and the delivery queue never read the message.

| Column        | Source                                            | Notes                                                                                                                                        |
| ------------- | ------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| `posts.title` | `Subject`                                         | Trimmed, cut to `[post] title_max_length`; `(no subject)` when empty                                                                         |
| `posts.body`  | The text part, or the HTML part converted to text | Whitespace collapsed to single spaces, table-border runs left out; at most 2000 runes, then `…`                                              |
| `post_emails` | Header fields and the message                     | `subject`, `from_name`, `from_address`, `to_addrs`, `cc_addrs`, `sent_at`, `message_id`, `notify_type`, `raw_mime` (`bytea`, lz4-compressed) |

`post_emails` follows its post: the foreign key cascades on delete, and the retention prune removes both halves together. `notify_type` is one of `info`, `success`, `warning`, `failure` and `info` by default; it only decides the colour of the Feishu card header.

**One message is one post per user.** The partial unique index `post_emails_user_message_uidx` on `(user_id, message_id)` covers rows with a Message-ID. Ingest looks the message up before storing, and on a unique violation — two deliveries racing past the lookup — looks it up again; either way the existing post's QID is returned and nothing is delivered a second time. An SMTP relay retries after a failure, so the same message can arrive more than once. A message without a Message-ID cannot be recognized and is stored every time.

## Ingest

`POST /:post_key` creates both kinds of post, under the Post Key middleware and the `public_write` rate limit. The handler reads `kind` before binding anything else (`backend/internal/api/rest/v1/post.go`).

| `kind`                          | Bound as                                             | Response     |
| ------------------------------- | ---------------------------------------------------- | ------------ |
| absent, `null`, or `"markdown"` | `{ title, body }`, validated as it always was        | 201 `{ id }` |
| `"email"`                       | `{ kind, raw, notify_type? }` — `raw` is base64 MIME | 201 `{ id }` |
| anything else                   | Not bound                                            | 422, `kind`  |

| Status | Field                 | Code                | When                                                                         |
| ------ | --------------------- | ------------------- | ---------------------------------------------------------------------------- |
| 422    | `kind`, `notify_type` | `not_one_of`        | The value names no post kind, or no notify type                              |
| 422    | `raw`                 | `required`          | `raw` is missing                                                             |
| 422    | `raw`                 | `field_violation`   | `raw` is not standard base64                                                 |
| 422    | `raw`                 | `email_too_large`   | The decoded message exceeds `[post] email_max_bytes`                         |
| 422    | `raw`                 | `email_unparseable` | The bytes are not a message: no mail header, or a malformed MIME header line |

A message with damaged parts — a missing closing boundary, a truncated transfer encoding, an unknown charset — parses with what could be read and is stored. Ingest reads only the header fields and the excerpt (`parseEmail` in `backend/internal/service/post/email.go`); `enmime/v2` does the parsing. `Subject` and `From` are decoded per RFC 2047; `To` and `Cc` are stored as display names with addresses, or the header verbatim where it lists no address; `Date` becomes `sent_at`; `Message-ID` loses its angle brackets.

## Rendering

The page is rendered by the same cache-fronted path as a Markdown post: on a miss, `renderEmailResult` (`backend/internal/service/post/post.go`) reads `post_emails`, runs the pipeline below, and caches the result; `RenderPostHTML` and `RenderPost` return it. The ETag is the xxhash of every field the page shows, not only of the frame document, so a changed sender or time invalidates it as well.

The pipeline is `renderEmail` and `prepareEmailHTML` in `backend/internal/service/post/email_render.go`:

1. `enmime/v2` parses the stored message into header fields, text and HTML parts, inline parts and attachments.
2. `golang.org/x/net/html` parses the HTML part into a tree. Markup nested beyond the parser's 512 open elements fails the parse, and the message falls back to its text part.
3. The tree's `<style>` elements are removed and their CSS kept for the frame document.
4. Every `cid:` reference is replaced by the data URI of the inline part it names, when that part is an image within budget; every other `cid:` reference is dropped.
5. Links are left alone; those without a scheme are dropped, except in-document `#fragment` links.
6. `bluemonday` sanitizes the body under the email policy; `<img>` tags then receive `referrerpolicy="no-referrer"`.

The email policy starts from `UGCPolicy`, as the Markdown policy does, and adds what mail is written in: inline `style` attributes whose declarations name one of 213 validated CSS properties; the `class` attribute; `bgcolor`, `border`, `cellpadding`, `cellspacing`, `background`, `align` and `width` on table elements; `face`, `color` and `size` on `font`; data-URI images; and `target="_blank"` with `rel="nofollow noreferrer noopener"` on external links. It skips the content of `svg`, `math`, `template` and `form`, and never admits `script`, `iframe`, form controls, `meta` refresh or vendor-prefixed (`mso-`) declarations.

| Limit                            | Value      | Effect on what exceeds it                                    |
| -------------------------------- | ---------- | ------------------------------------------------------------ |
| One inline image                 | 256 KiB    | Not inlined; the reference is dropped and the alt text shows |
| Inline images per message        | 2 MiB      | The rest are dropped                                         |
| Element nesting in the HTML part | 512        | The HTML part is not rendered; the text part is shown        |
| Excerpt in `posts.body`          | 2000 runes | Cut, followed by `…`                                         |

Three fallbacks keep every message readable: an HTML part that sanitizes to nothing shows the text part; a message with only a text part shows it as `<pre class="mp-plain">`; a stored message that no longer parses shows a notice above the download of the original.

`GET /:qid?format=raw` returns the stored message as `message/rfc822` with `Content-Disposition: attachment`, named `<qid>.eml`.

## Page

`backend/templates/email.html` is the server-rendered public page: the sender's initial, display name and address, the time sent, a collapsible block with from, to, cc, date and Message-ID, the subject, the frame, the attachments (name and size, listed but not served), and a link to the raw message. A sender is shown by name with the address under it, or by address alone; a message that names no sender reads `(no sender)`, and one that names no recipient reads `(undisclosed recipients)`. The message body is the `srcdoc` of an `<iframe>` with `sandbox="allow-same-origin allow-popups allow-popups-to-escape-sandbox"` — no `allow-scripts`, so no script in the message runs. The frame document is complete and carries its own policy: `default-src 'none'; img-src data: https:; style-src 'unsafe-inline'; script-src 'none'; form-action 'none'; base-uri 'none'`.

The page's own policy admits what the shell and the frame need: `default-src 'none'; style-src 'self' 'unsafe-inline'; script-src 'self'; img-src https: data:; base-uri 'none'; form-action 'none'`. `backend/templates/email.js` — built to `/static/email.<hash>.js` by `cmd/buildcss`, like the stylesheet — shows the time in the viewer's zone and sets the frame's height from its document. Styles live in `backend/templates/post.css`.

## Feishu card

An email post is delivered through the delivery queue like any other post. `PostDeliveryService.Send` (`backend/internal/service/delivery/post_delivery.go`) reads the email half and `SendCard` (`feishu.go`) builds a card 2.0:

- `header.title`: the subject, as `plain_text`.
- `header.subtitle`: `Name · address`, as `plain_text`.
- `header.template`: `blue`, `green`, `orange` or `red`, for `info`, `success`, `warning` or `failure`.
- A `div` with the excerpt as `plain_text`, capped at `lines: 5`, then — when the message names a recipient — a notation-grey `div` with `to <recipients>`. The card carries no time: the chat shows when it arrived, and the page shows the time sent in the viewer's zone.
- With a channel `card_link_url`: an `hr`, then a full-width button `View Email` to the post. Without one, the card itself links to the post and there is no button.
- `config.summary.content`: `<sender>: <subject>`, at most 80 runes, for the chat list preview.

No text from the message is ever `lark_md` or `markdown`. The Markdown post's card is unchanged.

## Configuration

| Key                      | Default    | Meaning                                                      |
| ------------------------ | ---------- | ------------------------------------------------------------ |
| `[post] email_max_bytes` | `10485760` | Maximum size of a decoded message, in bytes; `0` = unlimited |

## Testing

- `backend/internal/service/post/email_test.go` — parsing, rejection, dedupe, the fallbacks, the sanitizer's keep and drop lists, CID inlining and its budgets, the ETag, the raw source.
- `backend/internal/infra/post_email_repo_test.go` — the transactional insert, the unique index, the CHECK constraints, cascade delete, the sender preload in lists.
- `backend/internal/service/delivery/feishu_email_test.go` — the email card's exact JSON, the notify-type colours, the unchanged Markdown card, the delivery path without and with an email reader.
- `backend/internal/api/rest/v1/post_email_test.go` — the differential test that a request without `kind` behaves as it did before kinds, the email request's success and error responses, the page, the raw download.
- `devops/mailrise/markpost_bridge_test.py` — the mailrise bridge, run inside the mailrise image as described in [the email notifications guide](../../docs/email-notifications.md).
