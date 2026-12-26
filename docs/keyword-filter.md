# Keyword Filter Expressions

English | [中文](keyword-filter.zh.md)

A delivery channel's `keywords` field holds a filter expression evaluated against the post **title** when the post is delivered. This page is the reference for the grammar, matching semantics, validation, and the Go-to-TypeScript contract.

## Overview

A post is pushed to a channel only when its title satisfies the channel's expression; otherwise the channel is skipped. An empty or whitespace-only expression matches every post.

The language is a plain boolean algebra over substring keywords: `a, b, c` is OR, `a & b` is AND, `!a` is NOT, parentheses group, and spaces are keyword content — `key word 1` needs no quotes. Malformed expressions are rejected at write time, so a stored expression never matches ambiguously.

## Grammar

```
expr   := or
or     := and  ( ("," | "|") and )*      # OR — lowest precedence, left-associative
and    := not  ( "&" not )*              # AND — left-associative
not    := "!" not | factor               # NOT — prefix, right-associative
factor := KEYWORD | "(" expr ")"         # terminal or grouped sub-expression
```

Precedence, tightest to loosest: `!`, then `&`, then `,` and `|`; parentheses override it.

## Operators

| Char    | Meaning      | Notes                                        |
| ------- | ------------ | -------------------------------------------- |
| `,`     | OR           | Equivalent to `\|`                           |
| `\|`    | OR           | Equivalent to `,`                            |
| `&`     | AND          |                                              |
| `!`     | NOT (prefix) | Right-associative; `!!a == a`, `!!!a == !a`  |
| `(` `)` | Grouping     | Overrides precedence; nests arbitrarily      |
| `"`     | Quoting      | Makes operator characters literal; see below |

Every other character — letters, digits, CJK, emoji, punctuation such as `+ / \ : ; @ # $ % ^ = ~` — is keyword content and needs no quotes.

## Lexing rules

### Spaces are content

An unquoted keyword is the longest run of characters containing none of the seven operator bytes, then trimmed of leading and trailing whitespace (including U+3000). Internal whitespace is preserved and takes part in matching.

- `key word 1` is one keyword.
- `C++`, `a/b`, `a\b`, `🚀go` and `错误` are single keywords.
- `a & b` is keyword `a`, operator `&`, keyword `b`.

### Quoting

Inside double quotes every operator is literal and leading and trailing spaces are preserved: `"a,b"` and `"a & b"` are single keywords. A literal double quote is written by doubling: `"say ""hi"""` is the keyword `say "hi"`, and `""""` is a single `"`.

The backslash is always literal: `a\b` is the keyword `a\b` even inside quotes.

### When quotes are required

Quotes are required only when a keyword contains one of `, | & ! ( ) "` or when its edge whitespace must survive; otherwise `"key word"` and `key word` are identical. Whitespace around operators is ignored. Adjacent factors with no operator between them are a syntax error — an explicit operator is the only way to combine them, which keeps the grammar unambiguous.

## Matching semantics

Each keyword is matched as a **case-insensitive substring** of the post title after normalizing both sides to Unicode NFC and lower-casing them (`strings.ToLower(norm.NFC(...))`, then `strings.Contains`).

| Dimension                          | Rule                                                             |
| ---------------------------------- | ---------------------------------------------------------------- |
| Match type                         | Substring, for quoted and unquoted keywords alike                |
| Case                               | Insensitive — Unicode default case folding via `strings.ToLower` |
| Normalization                      | Both sides normalized to Unicode NFC before comparison           |
| Matched field                      | Title only (`post.DeliveryJob.Title`)                            |
| Empty / whitespace-only expression | Matches everything (always deliver)                              |
| Regex / wildcards                  | Not supported — `*`, `?` and friends are literal characters      |

NFC normalization makes Korean, Vietnamese, and diacritic-bearing Latin text match whether either side arrived precomposed or decomposed. A quoted phrase is still a substring match: `"key word"` matches `the key word here`, not `the keyword here`.

## Validation and error handling

The service layer compiles the expression with `filter.Compile` in `Create` and `Update`; a parse failure returns the `ErrValidation` service error, rendered by the API as HTTP 422 with the byte position in the message: `invalid keywords expression: filter: parse error at pos 5: unexpected ','`.

Rejected shapes include empty operands, operators without operands, unbalanced or empty groups, unterminated quotes, adjacent factors without an operator, and the empty keyword (`""`), which would otherwise match every title.

`UpdateChannelParams.Keywords` is a `*string`, so an update distinguishes "field not provided" (leave unchanged) from "explicitly cleared" (empty string, matches everything).

At delivery time the expression is compiled again — short and cheap, no cache by design. A channel whose stored expression fails to compile is skipped with a log line rather than breaking the delivery loop.

## Known limitations

- **German `ß`**: `strings.ToLower("Straße")` is `straße`, not `strasse`, so `Straße` does not match a title written `STRASSE`; full case folding is deliberately not applied.
- **Turkish `İ` / `ı`**: not locale-folded; Unicode default casing applies.
- **Emoji sequences**: ZWJ sequences, skin-tone modifiers and flag indicators match byte-exactly after NFC, so differently composed emoji are different keywords.

## Full-width characters

The seven operators are ASCII-only; their full-width variants (`，`, `＆`, `｜`, `！`, `（`, `）`) are literal keyword content, keeping the grammar free of "which variants count" rules. CJK input methods emit full-width punctuation often, so `监控，告警` is one keyword, not an OR — the form's live preview shows that immediately.

## Integration

The matcher runs in `Dispatcher.Enqueue` (`internal/service/delivery/dispatcher.go`) before any attempt row is written: only matching channels produce attempts; the queue is described in [delivery.md](delivery.md).

The frontend port `frontend/src/lib/keyword-filter.ts` mirrors the grammar for live validation and narration only — the backend stays authoritative. Its structured error (code, 1-based code-point position, offending token) maps to localized messages, and the parsed expression narrates as a natural-language sentence per locale (en, zh-Hans, zh-Hant, ja). The channel dialog shows the preview, localized errors, and a syntax help popover with click-to-fill examples; see [frontend.md](frontend.md) and [the keyword filter input UX RFC](../.agents/rfcs/implemented/feature/2026-08-31-keyword-filter-input-ux.md).
