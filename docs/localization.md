# Localization

English | [中文](localization.zh.md)

markpost speaks four locales on both sides of the wire: the backend resolves server-side messages per request from the `Accept-Language` header, and the frontend renders its own messages with next-intl in the browser. This page owns the locale set, the backend message-source pattern, the frontend catalog and detection, and the contract between the two. Error rendering itself lives in [errors.md](errors.md); the client bootstrap lives in [frontend.md](frontend.md).

## Locale set

| Tag       | Language                     | Default |
| --------- | ---------------------------- | ------- |
| `en`      | English                      | ✅      |
| `zh-Hans` | Simplified Chinese           |         |
| `zh-Hant` | Traditional Chinese (Taiwan) |         |
| `ja`      | Japanese                     |         |

- Tags are BCP 47 and identical on both sides; requests carry the script-specific `zh-Hans` / `zh-Hant` tags, never the script-agnostic `zh`.
- English is the fallback language everywhere: a missing or unsupported language resolves to `en`.
- Adding a locale touches both trees: a new `backend/locales/<tag>.toml`, the tag in the `AcceptLanguage` list of the bundle in `backend/cmd/server/main.go`, and a new `frontend/src/i18n/locales/<tag>.json` listed in `availableLocales` in `frontend/src/i18n/constants.ts`.

## Backend messages

Backend locale files are TOML tables under `backend/locales/` — one per locale (`en.toml`, `ja.toml`, `zh-Hans.toml`, `zh-Hant.toml`), each keyed by message ID with the text in the `other` field.

- The bundle is registered as Gin middleware in `backend/cmd/server/main.go`: root `./locales`, TOML format, `AcceptLanguage` set to English, Simplified Chinese, Traditional Chinese, and Japanese, default language English.
- Locale detection reads `Accept-Language`; a missing header or an unsupported language falls back to English.

### Dual message source

Messages have two cooperating sources:

| Source                       | Content                                                            | Role                     |
| ---------------------------- | ------------------------------------------------------------------ | ------------------------ |
| `ErrCode.Message` in Go code | an `i18n.Message` literal with the ID and the English `Other` text | authoritative fallback   |
| locale TOML files            | one table per message ID holding the translation                   | non-English translations |

- The in-code English text is the authoritative fallback; `en.toml` mirrors the same IDs and English text so the bundle carries an English entry for every message.
- One message ID maps to one message: the `ID` in code and the table name in every locale file must match exactly. A missing table entry falls back to English rather than failing.
- Placeholders use Go `text/template` syntax (`{{.Field}}`, `{{.Min}}`), filled from the template data of the call.

### Rendering

- `apierr` is the single error-rendering entry point: it resolves the message through the localizer with the code's own message as `DefaultMessage` and the error's template data, falling back to the code's embedded English text when the lookup returns empty. The fallback order is requested locale, default language (`en`), the in-code `DefaultMessage`, then the code's `Other` text; rendering never fails.
- Validation field errors render each `FieldDetail` through its own `ErrCode` and template; the template data carries `Field` and `Param` plus the code's placeholder name (for example `Min`).
- Non-validation codes carry dynamic template data through `Error.Data` (for example the lockout minutes).
- Handlers returning a human-readable success or notice message resolve it through the same localizer with an inline default message and message ID — the logout response is the live example.

### Message IDs

All lowercase with underscores, grouped by feature prefix:

| Category                    | Pattern                  | Examples                                                   |
| --------------------------- | ------------------------ | ---------------------------------------------------------- |
| Error messages              | `error.<code>`           | `error.invalid_credentials`, `error.not_found`             |
| Field validation messages   | `error.validation_<tag>` | `error.validation_required`, `error.validation_min_length` |
| Success and notice messages | `<feature>.<action>`     | `auth.logout_success`                                      |
| Health checks               | `health.<key>`           | `health.running`                                           |

Success messages carry no `error.` prefix.

Adding a backend message: declare the `i18n.Message` literal (ID plus English text) on the owning `ErrCode` in its domain error file, then add the same ID with translations to all four locale files. The `tagRegistry` in `backend/internal/api/rest/v1/common.go` maps validator tags to their error codes and placeholder names; a new validation rule is one entry there.

## Frontend messages

- next-intl runs in pure client mode: `NextIntlClientProvider` receives the locale and messages from a client provider. There is no `getRequestConfig`, no `i18n/request.ts`, and no server `getLocale()` / `getMessages()` — those server-only APIs are unavailable under the static export ([the static-export decision](../.agents/rfcs/implemented/architecture/2026-07-15-frontend-static-export.md)).
- Catalog: one JSON file per locale under `frontend/src/i18n/locales/`, nested objects grouped by namespace, about 720 keys per locale. `en.json` is the baseline; the other three are maintained by hand alongside it.
- `frontend/src/i18n/locales.test.ts` guards the catalog: every message must parse as ICU MessageFormat in its locale, and all four files must carry the identical key set.
- Keys are dot-separated with a feature namespace prefix mirroring routes and components (`dashboard.*`, `delivery.*`, `admin.*`, `login.*`, `common.*`, `landing.*`, `network.*`, and so on). Components read them with `useTranslations(namespace?)`; `useLocale()` returns the current locale.

### Detection and persistence

- Detection order in `frontend/src/utils/i18n.ts`: the stored preference in `localStorage` under the key `locale`; then `navigator.languages` matched against the supported tags (`zh-CN` / `zh-SG` → `zh-Hans`, `zh-TW` / `zh-HK` / `zh-MO` → `zh-Hant`, `en*` → `en`, `ja*` → `ja`); then `en`.
- The preference lives in `localStorage` only — no cookie is written, because the backend reads locale from the `Accept-Language` header.

### Client bootstrap

- Switching or loading a locale dynamically imports that locale's JSON chunk (`loadMessages`). `LocaleProvider` renders `AppShellSkeleton` until the first chunk resolves, so no `useTranslations` call ever runs against empty messages.
- Applying messages publishes the locale to `frontend/src/i18n/current.ts` and the message bundle to `frontend/src/i18n/messages.ts`, and sets `document.documentElement.lang`. The non-React API client reads the locale slot to send `Accept-Language` and the message slot (`tClient`) to word the client-constructed `network_error` / `timeout` / `parse_error` messages.

## Frontend-backend contract

| Dimension      | Rule                                                                                                                                                  |
| -------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| Locale set     | identical on both sides: `en`, `zh-Hans`, `zh-Hant`, `ja`                                                                                             |
| Tags           | identical BCP 47 tags                                                                                                                                 |
| Language relay | the frontend API client sends `Accept-Language: <current locale>` on every request; the backend translates error and notice messages from that header |
| Key style      | dot-separated feature prefixes on both sides (frontend `login.username`, backend `error.invalid_credentials`)                                         |

The user picks a language, the choice is stored in `localStorage`, the API client reads the current locale slot, every request carries `Accept-Language`, and the backend answers with messages in that language.
