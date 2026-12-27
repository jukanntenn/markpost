# Markdown rendering

English | [中文](markdown-rendering.zh.md)

How a Markdown post becomes a sanitized HTML page. The render cache, ETag, and HTTP headers around this pipeline are specified in [caching.md](caching.md); email posts use a separate pipeline in [email-posts.md](email-posts.md).

## Pipeline

1. **Markdown to HTML** — goldmark with the GFM extension, raw HTML enabled (`WithUnsafe`) and hard line breaks (`WithHardWraps`); the default emphasis parser is replaced by the CJK-aware one below.
2. **Raw-text neutralization** — the opening `<` of raw-text and RCDATA elements (`script`, `style`, `iframe`, `noscript`, `noframes`, `noembed`, `textarea`, `title`, `xmp`, `plaintext`) is escaped so an unterminated literal tag in prose cannot make the tokenizer swallow the rest of the document before sanitization sees it.
3. **Sanitization** — bluemonday's `UGCPolicy` allowlist, extended to permit the GFM task-list checkbox attributes and to force `target="_blank"` plus `rel="noopener noreferrer"` on fully qualified links. Script tags, iframes, event handlers, and non-http(s) URL schemes are stripped.
4. **Image referrer policy** — every rendered `<img>` receives `referrerpolicy="no-referrer"`, so hosts with Referer allow-lists still serve embedded images.
5. **Minification** — the sanitized HTML is minified and inserted into `backend/templates/post.html`, whose stylesheet link carries the build-fingerprinted `post.<hash>.css`.
6. **ETag and caching** — the ETag is an xxhash64 of the minified HTML; the rendered result is cached under the post's QID with singleflight collapsing concurrent misses. The raw-source read path returns `# <title>\n\n<body>` with its own cache variant.

<a id="page"></a>

## Page

`backend/templates/post.html` is the server-rendered public page: the shell both post kinds share, the title, and the sanitized body. The shell is the markpost lockup above the content and a centred `Powered by Markpost` below it; both link to `server.public_url`, or to the project's repository where that is unset (`config.SiteURL()`). The page is `<html lang="en">`, titled `<title> | Markpost`, with the mark as its favicon.

`backend/templates/post.css` sets both post pages in the Ember Studio tokens of `frontend/src/app/globals.css` — warm neutrals, terracotta `#C2410C` links, 12px cards — in the system font stack, on a card `80ch` wide and as tall as its content. Its policy, `default-src 'none'; style-src 'self'; img-src 'self' https:; base-uri 'none'; form-action 'none'`, admits the stylesheet, the mark, and the images a post embeds. The email post's page lays its own content out in the same shell ([email-posts.md](email-posts.md#page)).

## CJK emphasis

CommonMark's emphasis flanking rules treat Unicode punctuation as closing-hostile, so a `**` immediately after CJK fullwidth punctuation (for example a fullwidth right parenthesis) cannot close and the delimiter pairs mis-align. `backend/internal/service/post/cjk_emphasis.go` registers a custom inline parser that scans delimiters with a CJK-aware predicate treating fullwidth punctuation as neutral. goldmark orders inline parsers by ascending priority and takes the first match, so the parser is registered at priority 400, below the default emphasis parser's 500; a higher priority would never run.

## Known limitations

### Single tilde strikethrough

A literal `~` in post prose — most often a home-directory path such as `~/GitHub` — is parsed as a strikethrough delimiter. A paragraph containing two single tildes has everything between them wrapped in `<del>`, with both tildes consumed. This follows the GFM specification (§6.5 accepts one or two tildes) and goldmark exposes no option to require `~~`; `~~text~~` strikes as intended, while single-tilde content is at risk.

The accepted fix direction is to replace the `extension.GFM` bundle with its sub-extensions and substitute a double-tilde strikethrough extender built on `parser.ScanDelimiter` with length 2 plus the exported strikethrough AST node and renderer. Posts render on read, so no data migration accompanies that change.
