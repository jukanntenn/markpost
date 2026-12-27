# RFC: Brand-aligned post pages and email card

Status: implemented

English | [中文](2026-12-26-brand-aligned-post-pages-and-email-card.zh.md)

## Problem

The two public post pages and the Feishu card of an email post are what a reader sees of markpost, and none of them looked like markpost. `backend/templates/post.css` set both pages in cool slate and blue — `#0f172a`, `#2563eb`, `#f6f7f9` — the opposite of the Ember Studio palette that `frontend/src/app/globals.css` is the source of: warm stone neutrals, terracotta `#C2410C` for what is interactive, and "avoid cool grays or blue-tinted neutrals" among its rules. The markpost mark was on neither page; the brand was a line of text at 60% opacity that linked to `/dashboard`, which a reader who does not own the post cannot use.

The email page borrowed the Markdown page's hero size for a subject (`clamp(28px, 3.2vw, 40px)`), laid its card out wider than the Markdown page's (`94ch` against `80ch`), and listed a message's attachments by name, though none of them could be fetched on its own; its one other action, the raw message, sat centred under what the reader came for. The frame that shows the message painted no background: under the page's dark theme, a message that set none showed black text on `#0f172a`. It gave a message no inset and no type either, and kept of what a message set on its `<body>` only `bgcolor`: a message styled there showed flush against the frame's edge in the browser's serif. And it had no way into the dark theme but a white box inside the page.

The email card was the same message's notification, and read as an anonymous one. Nothing on it named markpost. It stated its type by the colour of the header alone. It showed the recipient on a grey `to` line and no cc. On a channel without a `card_link_url` the whole card linked to the post, and nothing on the card said so.

## Decision

**Both post pages share one shell, and it is markpost's.** A brand lockup sits above the content — the mark in terracotta and the wordmark `Markpost` — and a centred signature below it, `Powered by Markpost`, in which `Markpost` is a link. Both links carry the deployment's public address, `server.public_url`; a deployment that names none links to the project's repository. `config.SiteURL()` is the one place that decides, so the card and the pages cannot disagree. The address comes from configuration and never from the request's `Host`: a post page is one cached response, served under whatever host reaches it. `/dashboard` is no longer linked from a public page; it is the owner's console.

**Everything the pages draw comes from the Ember tokens.** `post.css` names the palette, radii and type scale of `frontend/src/app/globals.css` — background `#FAFAF9`, surface `#F5F5F4`, border `#D6D3D1`, stone `#78716C` for secondary text, terracotta `#C2410C` for links, and the dark theme's values in oklch — on a 4px grid with 12px cards. The fonts stay the system stack: the public pages load no web font, their CSP changes only by `'self'` in `img-src`, for the mark, and CJK falls back natively. The Markdown post's card is `80ch` wide, as it always was, and as tall as its post; on a phone it is full-bleed. The email page lies in the same card, at its own 16px type, and draws no box of its own inside it: a message that draws one of its own would sit inside two. The page is `<html lang="en">`, because its strings are English, titled `<subject> | Markpost`, and carries the mark as its favicon from a content-hashed `/static/markpost.<hash>.svg`.

**The email page shows a message the way a mail client does.** The sender row leads: the initial avatar, the name, the address under it, the time right-aligned. `to <recipients>` opens the from/to/cc/date/message-id panel, on a raised surface in a two-column grid; the raw `.eml`, the one action the page keeps besides reading, sits in it with the headers, out of the reading line. The subject is a section heading (`--text-section`, 18→24px). The message lies on the card with no box of its own: the frame's document paints the card's surface in the viewer's theme ahead of the message's own styles, set from where the header starts and in the system's sans-serif at 16px, so a message that paints its own still wins. What a message sets on its `<body>` follows the sheet as the next rule — `bgcolor`, `text`, and its `style` attribute through the same sanitizer as any inline style — except a light page background, which is the card's to paint, and `display`, `position`, `visibility` and `opacity`, which would blank the frame. The page sizes the frame to its document, and the frame does not scroll: the message lies open down the card. The time is rendered in UTC, because the page is cached in no viewer's zone, and the page script shows it again in the viewer's. Attachments are not listed: they are not served one by one.

**A message follows the theme, carried or by its own hand.** The frame declares `color-scheme: light dark`. A message's colours are carried into the dark theme the way mail clients carry them: where a colour changes, `light-dark(written, carried)` is written beside it, so the light theme shows what was written. Type too dark to read in the dark theme is lifted with its hue kept; a light surface is turned dark, a little above the card; a light line is dimmed; an accent, an image and a dark surface stay as they are. The carry runs after the sanitizer, on what the sanitizer kept, and reads a colour as a name, a hex value, `rgb()` or `hsl()`, in a style sheet, a style attribute, `bgcolor` or `font color`. A message it cannot read in full — a gradient, a background image, a variable's colour, another colour function — is shown as written on light paper, which stays light in the dark theme and is inset where it shows against the card. So is one that declares itself for light, by `color-scheme` or its meta; one that handles the theme by `prefers-color-scheme` is left to it, on the theme's sheet.

**The card names its type and signs itself.** An email post's card 2.0:

- `header.icon` is Feishu's icon-library envelope (`standard_icon`, `mail_outlined`), coloured as the header.
- `header.template` and one `text_tag` — INFO, SUCCESS, WARNING or FAILURE — take the notify type's colour (`blue`, `green`, `orange`, `red`): the colour for a reader who can tell them apart, the word for one who cannot.
- The title, the subtitle (`Name · address`), the excerpt (`plain_text`, five lines) and `config.summary.content` are what they were.
- `div.fields` carries TO and, where the message names any, CC, each half a row, as `plain_text`.
- A full-width `primary` button, `View full email`, leads to the post on every card: on a channel with a `card_link_url` beside the whole-card link, on one without it in place of a link nothing on the card shows.
- After a rule, a centred grey `div` reads `Powered by [Markpost](<site URL>)` in `lark_md`. It is the card's one `lark_md`: its text is markpost's, not the message's.

The Markdown post's card is byte-for-byte what it was.

## Alternatives considered

**The markpost logo as the card icon (`custom_icon`).** Its `img_key` comes from the upload-image API, which only a Feishu application can call; a webhook bot cannot, so every deployment would upload the mark once and configure its key per channel. The library's envelope reads as "email" and asks nothing of the deployment.

**The brand fonts on the public pages.** Playfair Display and Source Sans 3 are the app's signature, but the app loads them from Google Fonts, the public pages' CSP admits no font source, a public page owes its readers no third-party request, and neither face covers CJK. The token palette carries the brand; the system stack carries the text.

**The brand address from the request.** One cached page serves every host, so the address would be whichever host warmed the cache.

**Carrying nothing from `<body>`, as before.** Mail clients show a message as its sender styled it: the font, the inset and the page colour a message sets on its body are the message's design. The declarations pass the same sanitizer as every inline style, and the four that could blank the frame are dropped.

**Listing attachments as before.** "Listed, not served" shows a reader files they cannot open. The `.eml` download keeps them.

**A box around the message, and the raw message in the signature.** A box of the message's own inside the card: a message that draws a card of its own sat inside two. The message lies on the card, and the `.eml` sits with the headers.

**No card on the email page.** Its content would lie where the Markdown card's text does, on the page's own background. Rejected on review: the email page is to look as the Markdown post does, the card included.

**Inverting the message, or restyling it in the browser.** `filter: invert()` turns the message's images and accents with its page, and a script restyling the frame would show the light message first. The carry is decided as the page is rendered.

**Carrying every message.** One the carry cannot read in full would be carried halfway, its type lifted off a background image. It stays as written.

**No button where the card itself links.** The card's previous behaviour, pinned by a test: without a channel `card_link_url` the whole card linked to the post and no button was drawn. It loses to what every notification card a reader knows does: the way in is visible, and its label says what is behind it. Feishu marks a linking card with an icon in a corner, which is not a label.

**`column_set` for the recipients.** Verified, and two elements per cell where `fields` is one.

## Consequences

- The pages and the card ship as decided above. `post_shell_test.go`, `email_test.go`, `email_carry_test.go` and `feishu_email_test.go` pin them: the lockup and the signature with their two links on both pages, the title, `lang`, the favicon, no attachment list, the four `notify_type`s' icon colours and tags, TO and CC fields, the button on every channel, and the signature's two destinations.
- What Feishu admits was settled by sending cards to a live webhook. Feishu accepts any card at send time — an invented icon token returns `code: 0` — so a token is found only in the enumeration, and `mail_outlined` is the enumeration's own. A card whose `fields` values are `plain_text` — the reference shows `lark_md` only — is accepted; whether the values render is what the eye confirms on the first delivered card. `column_set` is the fallback.
- On the running build the pages were checked at 1280, 768, 390 and 320 px in both themes: the email page's card matches the Markdown card's geometry on every width, the frame's surface is seamless on the card, nothing scrolls inside the frame, and neither page scrolls sideways.
- Every email post's ETag changes once, because its page data no longer carries attachments and its time changed format.
- The carry can still misjudge a colour: a status colour a shade short of reading on dark — `red`, at 4.4:1 — is lifted; one that reads, `#16a34a`, stays. The thresholds sit in one function.
- Browsers without `light-dark()` — before Chrome 123, Safari 17.5 and Firefox 120 — keep the declaration written before each pair, and show the message as written on the sheet's light colours.
- A reader loses the names of a message's files. They remain in the `.eml`.
- Clients older than Feishu 7.20 see the upgrade notice for any JSON 2.0 card, as they did before.
