# Email Posts

English | [中文](email-posts.zh.md)

An email post is a post markpost creates from an RFC 5322 message instead of a Markdown document: its data model, ingest contract, rendering pipeline, page and Feishu card. The rationale is in [the email posts RFC](../.agents/rfcs/implemented/feature/2026-12-20-email-posts.md); routing mailrise to markpost is [the email notifications guide](email-notifications.md).

## Model

An email post is a row in `posts` with `kind = email` plus exactly one `post_emails` row keyed by `post_id` (migration `000012_email_posts`; models in `backend/internal/domain/post/`). Everything every post needs stays on `posts`, so no read path touches the message. `post_emails` carries `user_id`, timestamps, cascading foreign keys to `posts` and `users`, the header fields the page and card show, `notify_type` (`info`, `success`, `warning`, `failure`; default `info`, only colouring the Feishu card header) and the lz4-compressed original in `raw_mime`; retention pruning removes both halves together.

`posts.title` is the trimmed `Subject` cut to `[post] title_max_length`, or `(no subject)` when empty; `posts.body` is the excerpt — the text part, or the HTML part converted to text, whitespace collapsed and table-border runs dropped, at most 2000 runes plus `…`.

**One message is one post per user.** The partial unique index `post_emails_user_message_uidx` covers `(user_id, message_id)` where `message_id <> ''`. Ingest looks the message up before storing and again on a unique violation from two racing deliveries; either way the existing QID is returned and nothing is delivered twice. A relay retries, so a message without a Message-ID cannot be recognized and is stored every time.

## Ingest

`POST /:post_key` creates both post kinds, behind the Post Key middleware and the `public_write` rate limit. The handler reads `kind` from the raw request bytes before binding anything else (`backend/internal/api/rest/v1/post.go`): absent, `null` or `"markdown"` binds `{ title, body }`; `"email"` binds `{ kind, raw, notify_type? }` with base64 MIME `raw`; anything else is not bound and fails 422 on `kind`. Both return 201 `{ id }`.

Email requests fail 422 with a field error: `kind` or `notify_type` naming no known value (`not_one_of`), missing `raw` (`required`), `raw` not standard base64 (`field_violation`), a decoded message over `[post] email_max_bytes` (`email_too_large`), or bytes that are not a message — no mail header or a malformed MIME header line (`email_unparseable`).

A message with damaged parts (missing closing boundary, truncated transfer encoding, unknown charset) parses with what could be read and is stored. Ingest reads only the header fields and the excerpt (`parseEmail` in `backend/internal/service/post/email.go`, via `enmime/v2`): `Subject` and `From` are RFC 2047-decoded, `To` and `Cc` keep display names with addresses or the header verbatim, `Date` becomes `sent_at`, and `Message-ID` loses its angle brackets.

## Rendering

The page renders through the same cache-fronted path as a Markdown post: on a miss, `renderEmailResult` (`backend/internal/service/post/post.go`) reads `post_emails`, runs the pipeline and caches the result. The ETag hashes every field the page shows, not just the frame document, so a changed sender or time invalidates it.

The pipeline is `renderEmail` and `prepareEmailHTML` in `backend/internal/service/post/email_render.go`:

1. `enmime/v2` parses the stored message into header fields, text and HTML parts, inline parts and attachments.
2. `golang.org/x/net/html` parses the HTML part; nesting beyond 512 open elements fails the parse and falls back to the text part.
3. `<style>` elements are removed and their CSS kept for the frame document; a `cid:` reference becomes the data URI of the inline image it names within budget, and other `cid:` references are dropped.
4. Links without a scheme are dropped (in-document `#fragment` links aside), and `bluemonday` sanitizes the body under the email policy; `<img>` tags then receive `referrerpolicy="no-referrer"`.

The email policy extends `UGCPolicy` (as Markdown's does) with what mail is written in: inline `style` attributes for validated CSS properties, `class`, presentational table and `font` attributes, data-URI images, and `target="_blank"` with `rel="nofollow noreferrer noopener"` on external links. It skips `svg`, `math`, `template` and `form` content, and never admits `script`, `iframe`, form controls, `meta` refresh or `mso-` declarations.

Budgets: one inline image 256 KiB (dropped, alt text shows) and 2 MiB of inline images per message (rest dropped). Fallbacks: an HTML part sanitizing to nothing shows the text part; a text-only message shows `<pre class="mp-plain">`; an unparseable stored message shows a notice above the download of the original. `GET /:qid?format=raw` returns the message as a `message/rfc822` attachment named `<qid>.eml`.

<a id="page"></a>

## Page

`backend/templates/email.html` is the server-rendered public page in the card and shell both post kinds share ([markdown-rendering.md](markdown-rendering.md#page)); it draws no box of its own around the message. It shows the sender row — the initial avatar, the name, the address, and the right-aligned time — a `to <recipients>` line that opens the from/to/cc/date/Message-ID details and the raw-message link, the subject, and the message. Attachments are not listed: they are not served one by one. No sender reads `(no sender)`, no recipient `(undisclosed recipients)`.

The message is the `srcdoc` of an `<iframe>` with `sandbox="allow-same-origin allow-popups allow-popups-to-escape-sandbox"` — no `allow-scripts`, so no script in the message runs — sized to its document by `backend/templates/email.js` (built by `cmd/buildcss` to `/static/email.<hash>.js`), which also shows the UTC-rendered time in the viewer's zone and shrinks a message laid out wider than the frame to fit; the frame never scrolls. The frame document paints its sheet ahead of the message's styles — the card's surface in both themes, set from where the header starts, in the system's sans-serif — then what the message sets on its `<body>`: `bgcolor`, `text` and its `style` through the same sanitizer as any inline style, minus a light page background and `display`, `position`, `visibility` and `opacity`. The frame carries its own policy: `default-src 'none'; img-src data: https:; style-src 'unsafe-inline'; script-src 'none'; form-action 'none'; base-uri 'none'`.

A message follows the theme (`backend/internal/service/post/email_carry.go`). After the sanitizer, every colour the carry reads — a name, hex, `rgb()` or `hsl()`, in the style sheet, a style attribute, `bgcolor` or `font color` — that changes in the dark theme is written again as `light-dark(written, carried)`: dark type is lifted with its hue kept, a light surface turns dark, a light line is dimmed, and the rest stays. A message with a gradient, a background image, a variable's colour or another colour function is shown as written on light paper, which stays light in the dark theme, as is one that declares `color-scheme` or its meta for light; one with `prefers-color-scheme` keeps its rules on the theme's sheet. The page's own policy admits what the shell and frame need: `default-src 'none'; style-src 'self' 'unsafe-inline'; script-src 'self'; img-src 'self' https: data:; base-uri 'none'; form-action 'none'`; styles live in `backend/templates/post.css`.

## Feishu card

An email post is delivered through the delivery queue like any other post. `PostDeliveryService.Send` (`backend/internal/service/delivery/post_delivery.go`) reads the email half and `SendCard` (`feishu.go`) builds a card 2.0, whose shape is decided by [the brand-aligned pages and card RFC](../.agents/rfcs/implemented/feature/2026-12-26-brand-aligned-post-pages-and-email-card.md):

- `header.icon` is Feishu's icon-library envelope (`standard_icon`, token `mail_outlined`). `header.template` is `blue`, `green`, `orange` or `red` for `info`, `success`, `warning` or `failure`, and `header.text_tag_list` carries one tag of the same colour — INFO, SUCCESS, WARNING or FAILURE.
- `header.title` is the subject and `header.subtitle` is `Name · address`, both `plain_text`.
- A `div` with the excerpt as `plain_text` capped at `lines: 5`; where the message names recipients, a `div` whose `fields` hold TO and CC, each `is_short` and `plain_text`. No time is shown: the chat shows when it arrived.
- A full-width `primary` button, `View full email`, to the post on every card; a channel's `card_link_url` is what the whole card then links to.
- An `hr`, then a centred notation-grey `div` in `lark_md`: `Powered by [Markpost](<site URL>)`, the site URL being `config.SiteURL()`.
- `config.summary.content` is `<sender>: <subject>`, at most 80 runes, for the chat list preview.

No text from the message is ever `lark_md` or `markdown`; the signature is the card's only `lark_md`, and the Markdown card keeps its own shape.

## Configuration

`[post] email_max_bytes` bounds the decoded message size in bytes; default 32768, `0` unlimited.
