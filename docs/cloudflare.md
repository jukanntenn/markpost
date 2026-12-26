# Cloudflare CDN

English | [中文](cloudflare.zh.md)

markpost ships as self-hostable software and runs as an official SaaS instance; nothing SaaS-specific is baked into application code or configuration defaults, and the Go binary and config schema are identical in every mode. This page specifies the three modes, Cloudflare onboarding, origin protection, the cache rules and purge contract, and the Caddyfile per mode. Cache design is in [caching.md](caching.md); operator steps in [deployment-cloudflare.md](deployment-cloudflare.md); environments in [deployment.md](deployment.md).

## Deployment modes

The three modes differ only in deployment topology, Caddyfile and DNS.

| Mode                          | Origin    | DNS                           | TLS termination                                                                                 | CDN | Caddyfile                                                                                | Typical use                        |
| ----------------------------- | --------- | ----------------------------- | ----------------------------------------------------------------------------------------------- | --- | ---------------------------------------------------------------------------------------- | ---------------------------------- |
| **SaaS**                      | VPS       | domain → Cloudflare (Proxied) | Cloudflare edge (visitor side) + Origin CA on the host Caddy gateway (origin side, Full strict) | yes | host gateway `markpost.caddy.j2` + `Caddyfile.production.j2` (plain HTTP, loopback-only) | official instance                  |
| **Self-hosted (with domain)** | VPS / NAS | domain → origin IP (DNS-only) | Caddy automatic Let's Encrypt + HTTPS redirect                                                  | no  | per-domain wrapper importing the baked core                                              | personal / small-team self-hosting |
| **Homelab**                   | NAS       | none (LAN IP:port)            | none (plaintext HTTP)                                                                           | no  | `docker/Caddyfile` (`:2053`, no TLS)                                                     | home network, trusted LAN          |

**The CDN is a precondition for the SaaS reference instance only.** A 3 Mbps origin cannot serve hundreds of reads per second directly; self-hosted instances on fatter pipes run without one. Nothing breaks without a CDN: all cache logic lives at the origin, and the CDN only adds an edge tier.

## SaaS onboarding

```
Visitor ──HTTPS:443──> Cloudflare edge (proxied, Full strict) ──HTTPS:443──> host Caddy gateway (Origin CA) ──HTTP──> 127.0.0.1:8080 → container Caddy :2053 ──> Go :7330 / static export
```

The edge listens on 443 and connects to the origin on 443, terminated by the host's shared systemd Caddy gateway (`import /etc/caddy/conf.d/*.caddy`), which reverse-proxies the domain to the container's loopback-published port. The container's Caddy serves the Next.js static export and proxies the API paths to the Go binary; there is no Node server. Neither Caddy runs automatic Let's Encrypt: a proxied domain resolves to Cloudflare IPs, so an ACME HTTP-01 challenge never reaches the VPS.

### DNS and the orange cloud

1. Add the domain to Cloudflare (Free plan).
2. Create an **A record** whose content is the **VPS real IP**.
3. Set the record to **Proxied (orange cloud)**.
4. Point the registrar's nameservers at the Cloudflare-assigned pair.

With the orange cloud on, a public DNS query returns a Cloudflare anycast IP, not the VPS IP; the VPS IP in the A record is seen only by Cloudflare for origin pulls, while DNS-only would answer with the server's real address. Only A/AAAA/CNAME records can be proxied; MX and TXT are always DNS-only. Proxied records have a fixed TTL of Auto (300 s, not editable).

### TLS: Full (strict) and the origin port

Cloudflare splits TLS into two independent segments: visitor to edge, terminated at the edge with a Cloudflare-managed certificate, and edge to origin, governed by the SSL/TLS mode in the dashboard. markpost selects **Full (strict)**: the origin certificate must be valid, publicly trusted or a Cloudflare Origin CA certificate, and match the hostname. Flexible is explicitly discouraged for applications with login, and markpost has login, admin write paths and password change.

**Port.** Visitors reach the edge on 443, and the origin leg must land on 443 too: of Cloudflare's proxied HTTPS ports, every one except 443 is cache-disabled, and re-enabling caching on them is Enterprise-only. Because 443 binds exactly one process, the VPS's shared host Caddy owns it and services join as `conf.d` site blocks; markpost's container publishes its plain-HTTP port loopback-only (`127.0.0.1:8080` → container `:2053`).

### Origin CA certificate

A Cloudflare Origin CA certificate is free, valid for 15 years, and trusted only by Cloudflare — no renewal overhead for a self-hosted origin behind the orange cloud. Create it under **SSL/TLS → Origin Server → Create Certificate** with RSA (2048), hostnames covering the domain and 15-year validity; download the certificate and the private key (shown once) and store them on the VPS (`/app/certs/origin.pem`, `/app/certs/origin.key`). The host gateway presents this certificate for the origin leg: a domain site block whose `tls` directive points at the files, deployed to `/etc/caddy/conf.d/markpost.caddy` from `devops/ansible/templates/markpost.caddy.j2`. The container Caddy listens on a bare port in plain HTTP (`devops/ansible/templates/Caddyfile.production.j2`).

### Origin protection

The orange cloud does not by itself stop someone who learns the VPS IP from connecting to it directly. Two layers apply to the **VPS host firewall**, not Caddy:

1. **Allowlist Cloudflare CIDRs, drop everything else** (the baseline). The authoritative list is `https://www.cloudflare.com/ips/`.
2. **Authenticated Origin Pulls** (optional hardening): mTLS where Cloudflare presents a client certificate, so requests outside Cloudflare get no response. It requires Full or Full (strict).

The CIDR allowlist is the packet-layer enforcement; Caddy's `trusted_proxies` handles forwarded headers, not packets. The `cloudflare_cidrs` Ansible var in `devops/ansible/group_vars/production/vars.yml` is the list's documented home — no template consumes it — and Cloudflare occasionally updates its ranges, so operators must resync the firewall.

### Client IP relay

Behind the orange cloud the origin sees only Cloudflare IPs as direct peers. `CF-Connecting-IP` carries the real client IP, Cloudflare overwrites any visitor-supplied copy at the edge, and the container's `backend_xff` Caddy snippet rewrites `X-Forwarded-For` from it so the application receives a single value; gin trusts only the loopback peer. The relay, its trust anchors, and why `gin.PlatformCloudflare` is not used are specified in [rate-limiting.md](rate-limiting.md).

## Caching

### What is cached

Cloudflare caches by file extension, not MIME type, and does not cache HTML or JSON by default; origin headers alone cannot extend eligibility. A **Cache Rule** makes post pages cacheable: `URI Path` `starts with` `/p-` → **Eligible for cache**, with the rule's Edge TTL left unset. Once eligible, the TTL comes from the origin: `RenderPost` serves HTML with `Cache-Control: public, max-age=300, s-maxage=3600`. Cloudflare honours origin cache headers (Origin Cache Control, on by default and not disableable on Free, Pro or Business), so those directives take real effect.

### Why writes and authenticated traffic are safe

Placing all traffic behind the orange cloud is safe because Cloudflare does not cache these:

- **Non-GET methods** are never cached, so every write — create, delete, password change, delivery writes — is proxied to origin.
- **`Authorization` responses** are not cached under Origin Cache Control unless `must-revalidate`, `public` or `s-maxage` is also present; markpost's authenticated routes carry none of them.
- **`Set-Cookie` responses** are not cached, so login, OAuth and refresh responses reach origin.

The only path intentionally edge-cached is the public read `GET /:qid`.

<a id="cf-cache-status-reference"></a>

### CF-Cache-Status

The `CF-Cache-Status` response header diagnoses cache behaviour:

- `HIT` / `MISS` / `EXPIRED` — served from edge cache / not in cache, fetched from origin / cached but TTL elapsed, revalidated synchronously.
- `REVALIDATED` / `UPDATING` / `STALE` — origin confirmed unchanged via a 304 / expired, serving stale while revalidating / expired and origin unreachable, serving stale.
- `DYNAMIC` / `BYPASS` — not eligible for caching / origin instructed bypass (`no-cache`, `private`, `max-age=0`, or `Set-Cookie`).
- `NONE` or `UNKNOWN` — Cloudflare answered before reaching the cache (Worker, WAF block, redirect).

If post pages consistently show `DYNAMIC`, the Cache Rule is missing or does not match `/p-*`; `MISS` then `HIT` on repeat confirms the cache works.

## Cache purge

### Purge API contract

markpost issues a best-effort **cache-tag purge** on post deletion:

- **Endpoint:** `POST https://api.cloudflare.com/client/v4/zones/{zone_id}/purge_cache`.
- **Authentication:** `Authorization: Bearer <api_token>` with a zone-scoped API Token holding **Zone → Cache Purge** — not the account-wide Global API Key.
- **Body:** `{"tags":["post-<qid>"]}`.
- **Best-effort, no retry:** a dropped or rate-limited request falls back to natural `s-maxage=3600` expiry.

`backend/internal/service/post/purger.go` implements exactly this with a raw `net/http` call and no SDK dependency; when the API token or zone ID is unset it returns a no-op purger that only counts a skip. The Free plan allows 5 purge requests per minute (a token bucket of 25), far above one tag per deletion. Purge is triggered only by active user or admin deletion (`DeletePostByQID`); the housekeeping `PruneExpired` deliberately does not purge — see [caching.md](caching.md).

### Cache-Tags

Cache-Tags are Cloudflare's surrogate keys. `RenderPost` sets `Cache-Tag: post-<qid>` on both the HTML and raw responses; Cloudflare associates the tag with the cached object, strips the header before delivering to visitors, and a purge by that tag forces a MISS on every object carrying it, regardless of how many `Accept-Encoding` variants the edge holds. Without this header, purge-by-tag matches nothing.

## Caddyfile selection by mode

- **Homelab** — the image-default `docker/Caddyfile`: global `auto_https off`, plain HTTP on `:2053`, `import markpost_site backend markpost_static` from the baked core `docker/caddy/core`, no `trusted_proxies`. There is no reverse-proxy chain, so `ClientIP()` works directly.
- **Self-hosted (with domain)** — a per-domain wrapper importing the baked core adds a domain site block, which enables Caddy's automatic HTTPS (Let's Encrypt) and the HTTP→HTTPS redirect. Because Caddy only serves that host, a direct `IP:port` request does not match and is not routed; compose should expose 80 and 443 for ACME. `[cloudflare]` is absent and the purger is a no-op.
- **SaaS** — two Caddies. The host gateway binds 443 with the Origin CA certificate (`markpost.caddy.j2`) and proxies to `127.0.0.1:8080`. The container wrapper (`Caddyfile.production.j2`: `auto_https off`, `import core`, `import markpost_site backend_xff markpost_static_cdn`) serves plain HTTP on `:2053`, published loopback-only: `backend_xff` adds `trusted_proxies private_ranges` and the `X-Forwarded-For` rewrite from `CF-Connecting-IP`, and `markpost_static_cdn` adds immutable `Cache-Control` on `/_next/static/*` plus a 5-minute `max-age` on static HTML pages.
