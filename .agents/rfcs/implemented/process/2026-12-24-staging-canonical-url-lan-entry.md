# RFC: Staging's canonical URL is its LAN entry

Status: implemented

English | [中文](2026-12-24-staging-canonical-url-lan-entry.zh.md)

## Problem

`public_url` is the base of every link markpost hands out: the page URL in each Feishu card (`buildPostURL` in `backend/internal/service/delivery/post_delivery.go`), the single CORS origin, and the OAuth redirect (`devops/ansible/templates/config.toml.j2`). Staging's producer and its delivery path are on the LAN: mailrise relays Grafana's alert mail to `markpost://<post-key>@markpost.lan.bytehome.fun`, the staging address in [the email notifications guide](../../../../docs/email-notifications.md). While staging's `public_url` named the tunnel entry, every card link left the LAN for a detour through the VPS and pointed at a host other than the one the mail had arrived on: the instance answered at two names, and the one it called canonical was not the one its consumers use.

## Decision

Staging's `public_url` is `https://markpost.lan.bytehome.fun` (`devops/ansible/group_vars/staging/vars.yml`). It is the LAN edge: nginx-proxy-manager on the staging host terminates TLS with the `*.lan.bytehome.fun` certificate and forwards to the published `host_port`, which keeps serving plain HTTP (`tls_profile: http`). Per consumer:

- **Card links** are `https://markpost.lan.bytehome.fun/<qid>`, reachable where that name resolves and routes: the LAN and EasyTier.
- **CORS** allows that one origin, and — gin-contrib/cors's rule — any request whose `Origin` names the host it was sent to; the frontend calls the API same-origin, so the LAN entry keeps working in a browser, as the tunnel entry did while it existed.
- **OAuth** stays disabled on staging (no client id is vaulted there), so the redirect URL is not in play.
- **Deploy verification** keeps polling `{public_url}` from the controller, so a staging deploy needs a controller that resolves and reaches the LAN name.
- **The tunnel entry** (`https://markpost.bytehome.fun`) served the same container as an alias until the public edge was retired, on 2026-12-25; it is not the value of `public_url`, and nothing watches it. [The availability monitor](../../../../docs/monitoring.md) watches the LAN entry — its homepage and `/api/v1/ready` — and, since 2026-12-26, dev's own LAN entry the same way ([observability wiring by name](2026-12-26-observability-wiring-by-name.md)).

## Alternatives considered

- **Keep the tunnel entry as `public_url`** (links open from any network). Lost: the alert path is LAN-only end to end (mailrise → LAN edge → staging), each card click left the LAN for a host one hop away, and the instance's canonical name differed from the address its mail arrives on.
- **Name the published port, as dev then did** (`http://<LAN IP>:<host_port>`). Lost: a plain-HTTP link where the environment already has a TLS entry, and a literal IP where the mailrise address uses a name — reasons that carried dev to its own LAN entry on 2026-12-26.

## Consequences

Bought: card links resolve on the path the alert mail itself takes, and the instance has one canonical name.

Cost: staging's links open only where the LAN name is reachable: the LAN and EasyTier, not the public Internet; a staging deploy runs from a controller that reaches it.

Verification: the rendered `config.toml` on the staging host carries the LAN URL in `[server]` and `[cors]`; with that config running, a request sent to the LAN entry passes the CORS middleware when it carries the LAN `Origin` and is answered 403 when it carries the tunnel one, while on the tunnel entry a request carrying its own origin still passes; the playbook's trailing health and version check passes against the LAN URL; a Grafana test notification relayed through mailrise is stored, delivered through the `alert` channel, and its page answers 200 at the LAN URL.
