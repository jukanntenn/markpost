# RFC: OpenID Connect sign-in

Status: implemented

English | [中文](2027-01-01-oidc-login.zh.md)

## Problem

markpost's only third-party sign-in was GitHub. A self-hosted deployment whose people hold accounts in an identity provider it runs itself — Pocket ID with passkeys, Authentik, Keycloak — could not offer them the one-click sign-in the GitHub button gives, so those users fell back to a per-application password, and the operator had no way to let the provider's own policy (passkeys, hardware keys, the provider's MFA) stand in for one. The GitHub flow had also folded "there is exactly one provider" into its state entry and its callback page.

## Decision

[The OpenID Connect page](../../../../docs/oidc.md) is the current-state reference; the paragraphs below record what that page would not re-derive on its own.

**One generic OpenID Connect provider under `[oauth.oidc]`.** Not a Pocket ID adapter: the protocol is the integration, and Pocket ID, Authentik and Keycloak all speak it. Pocket ID 3.1.0 is the provider the flow was verified against end to end; nothing in the code names it. `provider_name` labels the button; three keys (`issuer_url`, `client_id`, `redirect_url`) switch it on together, and an empty `client_secret` makes markpost a public client that authenticates with PKCE alone.

**The redirect machinery is shared, and the state entry names its provider.** The same-page redirect, the S256 challenge and the ten-minute one-time state are the GitHub ones. The state entry gains the provider and a nonce, and `consumeState` refuses a state at the wrong provider — the mix-up defence — so the callback URL stays `/auth/callback` for every provider while the sign-in that started in sessionStorage decides which endpoint completes it.

**The backend completes the code flow and verifies the ID token itself.** Discovery runs on the first sign-in and its document is kept for the process lifetime, so a provider that is down does not block boot; the key set is cached and refetched when a token names an unknown key, so a rotation is adopted at the next sign-in. RS256 and ES256 only, issuer, audience, expiry and nonce checked, the callback's `iss` parameter honoured when the provider sends one, and the userinfo subject cross-checked against the token. `golang.org/x/oauth2` and `golang-jwt/v5` were already in the module graph; no OIDC library was added.

**An identity is the `(issuer, subject)` pair; the email is a hint under one condition.** The first sign-in of an identity resolves the account in a fixed order: the account already bound to the pair, else — only when the provider reports `email_verified: true` and `link_by_email` is on — an account holding that email, else a new account. An account bound to another identity is never re-bound: the email moved, the identity did not. A username held by an unrelated account gets a numeric suffix; an email held by another account is left off the new account rather than failing the sign-in. The binding is two nullable columns on `users` under a partial unique index, not a second table: one user has at most one provider identity and every query that already reads `users` keeps doing so.

**The login page is rendered from `GET /api/v1/oauth/providers`.** Configured providers come first, then a divider, then the password form; a provider that is not configured is not rendered at all, so the page never shows a button that cannot work.

**The callback route sits outside the `(auth)` group.** The callback page stores the session and then navigates itself to the intended `?next=` page; the group's public-route guard redirected an authenticated visitor to `/dashboard` and could win that race. Verification in a real browser caught it as a lost deep link after a provider sign-in; moving the route fixed it without changing its URL.

**Logout ends the markpost session only.** markpost does not call the provider's end-session endpoint: the provider's session serves every application that shares it, and ending it on their behalf is not markpost's to do.

## Verification

The flow is exercised end to end in a real Chromium against a real Pocket ID 3.1.0 and the production markpost image, with nothing mocked; a CDP virtual authenticator speaks WebAuthn for the passkeys. Every claim below is a check that reads the browser, the provider's request log, or the `users` table. The screenshots in [assets/2027-01-01-oidc-login/](assets/2027-01-01-oidc-login/) come from that run, and its [check log](assets/2027-01-01-oidc-login/results.json) lists all 63.

| What the run proves                                                                                            | Screenshot                                                                                                                                                                                                                                              |
| -------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| A passkey sign-in: markpost's page, the provider's prompt, its consent screen, and the dashboard it returns to | [01](assets/2027-01-01-oidc-login/01-login-sso-first.png), [02](assets/2027-01-01-oidc-login/02-pocketid-passkey-prompt.png), [03](assets/2027-01-01-oidc-login/03-pocketid-consent.png), [04](assets/2027-01-01-oidc-login/04-dashboard-after-sso.png) |
| A deep link survives the round trip to the provider                                                            | [05](assets/2027-01-01-oidc-login/05-intended-url-posts.png)                                                                                                                                                                                            |
| The provider down at boot: a named message, password sign-in still working, and recovery without a restart     | [06](assets/2027-01-01-oidc-login/06-provider-down-toast.png), [07](assets/2027-01-01-oidc-login/07-provider-back.png)                                                                                                                                  |
| A genuine callback whose `iss` names another issuer is refused before any code is exchanged                    | [08](assets/2027-01-01-oidc-login/08-tampered-issuer.png)                                                                                                                                                                                               |
| A disabled account is refused with a clear notice                                                              | [09](assets/2027-01-01-oidc-login/09-user-disabled.png)                                                                                                                                                                                                 |
| The admin console says how an account signs in                                                                 | [10](assets/2027-01-01-oidc-login/10-admin-user-detail-oidc.png)                                                                                                                                                                                        |
| The sign-in page in Chinese, on a phone, and in dark mode                                                      | [11](assets/2027-01-01-oidc-login/11-login-zh-hans.png), [12](assets/2027-01-01-oidc-login/12-login-mobile.png), [13](assets/2027-01-01-oidc-login/13-login-dark.png)                                                                                   |

The same run also checks, without a screenshot: a sign-out followed by a sign-in that rides the provider's session with no passkey; a declined consent returning to a quiet login page with no session; an unverified email producing a separate account and a verified one adopting the existing account with its password intact; a forged state refused by the page and by the backend; and a refused callback's one-time state not being replayable.

## Alternatives considered

**A Pocket ID–specific integration.** Fewer knobs, and it would hard-code one vendor's labels and quirks for a protocol three popular providers speak identically. The generic provider costs one discovery document and one key set, and gives every conforming provider the same path.

**Several providers at once (`[[oauth.oidc]]`).** The state entry and the callback already carry the provider, so the protocol side would extend; the configuration, the button list and the account-mapping copy would each grow a dimension no deployment has asked for. One slot keeps the page and the docs to one shape; a second provider is a config and UI change, not a protocol one.

**A popup window.** The GitHub flow chose the same-page redirect for mobile Safari and blocked popups; a second interaction model for the second provider would split the failure branches. Reusing the redirect costs a full-page navigation on a low-frequency action.

**An OIDC library (`coreos/go-oidc`).** It would bring its own discovery cache and verifier at the price of a new direct dependency and its own opinion on which checks are on by default. The two libraries already present cover the exchange and the signature; the rest is a dozen explicit checks the tests name one by one.

**Linking by email without `email_verified`.** Some providers never verify, and an attacker who registers an unverified address at the provider would then sign in to the markpost account holding it. Requiring the flag costs Pocket ID users a separate account under that provider's defaults, and closes the hole.

**Linking by username.** Usernames are chosen, not asserted; `sub` is the only claim the provider guarantees stable. A same-named stranger would take over an account.

**Failing the sign-in when the email is already taken.** The user did nothing wrong and cannot fix it at the provider; a new account without the contested email signs them in, and the operator sees both rows in the admin list.

**A separate `oidc_identities` table.** It would model several identities per user, which the single provider slot and the no-re-bind rule both exclude. Two columns and a partial unique index keep the user row the one place an account is read.

**A provider segment in the callback path (`/auth/callback/oidc`).** It would force every provider's registered redirect URL to differ from the GitHub one and add a route per provider; the provider is already known at the callback from the sign-in that started it.

**Showing an unconfigured provider as a disabled button.** A control that cannot work is noise, and on a page whose only job is to get the user in.

**Contacting the provider on every authorization-URL request.** It would turn a cached document into a network round trip on every click, to report an outage the browser reports better a moment later. The reachable failure is the cold one, and it is the one the page names.

**The GitHub-login VIP grant for provider sign-ins.** The grant rewards a public, attributable identity at a known provider; an operator's own IdP asserts whatever its directory says. Provider sign-ins grant nothing.

## Consequences

A user of a self-hosted provider signs in with the provider's own credential — a passkey at Pocket ID — in one click, lands on the page they asked for, and rides the provider's session on the next visit; the password form and password sign-in work exactly as before, including while the provider is down.

What that costs: there is one provider slot, so a deployment behind two identity providers picks one; the discovery document lives for the process, so a provider that changes its endpoints needs a markpost restart; and Pocket ID reports `email_verified: false` until its `EMAILS_VERIFIED` setting or the per-user flag says otherwise, so under its defaults a provider account and a same-email password account stay separate until the operator sets the flag. There is no in-app account-linking screen: an existing account gains a provider identity only through a verified email at first sign-in, or through an operator. Migration `000013` adds two nullable columns to `users`.
