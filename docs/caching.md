# Read-path caching

English | [中文](caching.zh.md)

markpost's read-path caching and transmission minimization: three cache layers (browser, CDN, origin render cache), ETag/304, singleflight plus ristretto, the CDN purge contract, deletion invalidation, and compression. Operational Cloudflare details are in [cloudflare.md](cloudflare.md); rendering is in [markdown-rendering.md](markdown-rendering.md); throttling is in [rate-limiting.md](rate-limiting.md). Rationale: [the read-path performance pass RFC](../.agents/rfcs/implemented/architecture/2026-07-09-read-path-performance-pass.md) and [the cache purge observability RFC](../.agents/rfcs/implemented/feature/2026-09-03-cache-purge-observability.md).

## Scope and workload

markpost stores and distributes Markdown content — a notification, a temporary share, a paste — not social posts. Four facts shape the design:

- **Posts are write-once and immutable.** There is no edit path, so invalidation collapses to deletions and post bodies can be edge-cached aggressively.
- **Posts are short-lived.** The retention floor is 7 days.
- **The read path is the hot path.** Writes are low-frequency authoring (~0.12/s mean, hard-capped at 10 posts/minute and 1000 posts/day per user).
- **Two deployment contexts.** The project ships self-hostable and runs as an official SaaS instance; no SaaS-specific value is baked into application code or configuration defaults.

## Hardware envelope (SaaS reference instance)

| Resource        | Limit   | Notes                                                                                       |
| --------------- | ------- | ------------------------------------------------------------------------------------------- |
| CPU             | 2 cores | Shared by Caddy, Go, and Next.js in the markpost container; Postgres is a sibling container |
| Memory          | 2 GB    | Shared across all processes                                                                 |
| Disk            | 40 GB   | Postgres data, WAL, and container layers                                                    |
| Bandwidth       | 3 Mbps  | **375 KB/s peak** egress                                                                    |
| Monthly traffic | 1 TB    | 375 KB/s sustained for ~30.86 days ≈ 1 TB                                                   |

**Link equals quota.** Saturating 3 Mbps for a month consumes the entire 1 TB allowance; every byte saved is both link and quota headroom, so transmission minimization dominates CPU optimization. A 3 Mbps origin serves ~25 compressed pages/s (375 KB/s ÷ ~10 KB), making a CDN a precondition for the SaaS instance rather than an enhancement. Self-hosted instances on fatter pipes run without one; all cache logic lives at the origin.

## Three cache layers

| Layer               | TTL                                       | Invalidated by                                               |
| ------------------- | ----------------------------------------- | ------------------------------------------------------------ |
| Browser             | `max-age=300`                             | expiry only; the server cannot purge it                      |
| CDN                 | `s-maxage=3600`                           | expiry, synchronous origin revalidation, and cache-tag purge |
| Origin render cache | unbounded (key = QID + buildID + variant) | process restart; deletion or prune; release bump             |

**Only the post body is immutable — the HTML response is not.** The response bundles the body with a mutable shell (stylesheet `<link>`, footer brand, page skeleton) that changes when CSS or template upgrades. Hence the TTLs differ, and neither `immutable` nor a one-year CDN TTL applies to HTML.

- The **browser** cannot be purged by the server, so it gets 300 s; the next revalidation picks up a new shell.
- The **CDN** revalidates against the origin, so it holds the page for one hour; a changed shell returns `200` with a new ETag and fresh body. A one-year TTL would freeze a stale shell until manual purge, while one hour propagates renderer or CSS upgrades without a zone-wide purge.
- The **origin render cache** keys on QID plus release dimensions; a release bump rotates the namespace, and a new binary restarts the process and clears memory anyway.

## ETag design: hash the rendered response

`ETag` fingerprints what the client receives. Hashing the inputs (`body + title + cssHash + templateVersion`) fails when a goldmark or bluemonday upgrade changes the rendered HTML but not the inputs, letting CDN revalidation keep renewing a stale shell. Output hashing makes that impossible: any renderer, template, or CSS change automatically changes the ETag.

- Markdown HTML: `xxhash64` of the minified rendered HTML, the exact served bytes.
- Raw Markdown: `xxhash64` of `"# " + title + "\n\n" + body`.
- Email HTML: `xxhash64` of the JSON-encoded `RenderedEmail`, covering every field the page shows.
- Raw email: `xxhash64` of the original RFC 5322 message bytes.

`xxhash64` (`github.com/cespare/xxhash/v2`) replaces SHA-256: ETag generation needs no cryptographic collision resistance, xxhash is ~20× faster, and it arrives transitively via ristretto. The 64-bit value is hex-encoded to 16 characters; collision probability (2⁻⁶⁴) is negligible. It is computed once per miss inside `singleflight.Do`, so only the leader pays for hashing.

## Render-cache key and value

The key is `qid + ":" + buildID + ":html"` or `qid + ":" + buildID + ":raw"`. The value stores title, body, ETag, `createdAt`, the post kind, and the email page data for an email post; `createdAt` lets the handler emit `Last-Modified` without a DB round-trip. The renderer, template, and assets are constants within a process, so the QID alone determines output; a release restarts the process and clears the cache. `buildID` (`internal/web/buildid.go`, a compile-time short hash) defends against a future template hot-reload without restart, and the variant suffix separates HTML from raw.

## Render pipeline behind a miss

The pipeline (goldmark, raw-HTML neutralization, bluemonday sanitization, image referrer policy) is specified in [markdown-rendering.md](markdown-rendering.md). Cache-relevant steps: the singleflight leader reads the post by QID (sub-millisecond on the unique index), renders with a shared concurrency-safe goldmark instance, sanitizes with the shared bluemonday policy, adds the image referrer policy, and minifies; the minified output is cached and hashed for the ETag. Email posts parse the stored message with the running build's sanitizer at render time, and the resulting `RenderedEmail` is cached. Steps after the DB read are a pure function of the body, byte-identical until restart. The `?format=raw` variant skips goldmark and bluemonday. The leader fetches with `context.WithoutCancel`, keeping trace values while detaching the first caller's cancellation so one disconnect cannot fail all singleflight waiters.

## `singleflight` + ristretto, composed

The fast path is a ristretto `Get`; on a miss the request enters `singleflight.Do`, which re-checks the cache to avoid racing a concurrent fill.

| Layer                          | Defends against               | Mechanism               |
| ------------------------------ | ----------------------------- | ----------------------- |
| ristretto `Get` (outside `Do`) | repeats across time           | map lookup, nanoseconds |
| `singleflight.Do`              | concurrency within an instant | `WaitGroup` barrier     |
| ristretto `Get` (inside `Do`)  | race during leader execution  | double-checked fill     |

**ristretto** (`internal/service/post/cache.go`) uses TinyLFU admission: read access is Zipfian, and a plain LRU loses its hot set to a crawler sweep; TinyLFU admits a new entry only if it is hotter than what it would evict. `MaxCost` is in bytes (default 128 MiB via `[render] cache_size_bytes`; entries cost body length), writes are batched asynchronously, `NumCounters` defaults to 100000 (~10× expected keys), and `BufferItems` defaults to 64. `[render] enabled` disables the cache and the size can shrink for small instances; a construction failure logs and degrades to a no-op cache rather than aborting startup. `markpost.render_cache.hit_total` and `miss_total` count at the request decision point, not inside the cache, so the singleflight re-check does not inflate misses; both variants share the counters.

## HTTP cache headers

| Header                         | Value                                 | Why                                                                                                  |
| ------------------------------ | ------------------------------------- | ---------------------------------------------------------------------------------------------------- |
| `ETag`                         | quoted 16-hex xxhash                  | output fingerprint of the served representation                                                      |
| `Last-Modified`                | `Post.CreatedAt` as an HTTP date      | write-once posts make it the true last-modified time; secondary validator                            |
| `Cache-Control` (HTML and raw) | `public, max-age=300, s-maxage=3600`  | 5-minute browser freshness, 1-hour shared-cache freshness                                            |
| `Cache-Tag`                    | `post-<qid>`                          | one surrogate key covers both variants; Cloudflare strips it from visitors                           |
| `Vary`                         | `Accept-Encoding`                     | keeps gzip and zstd cache entries separate                                                           |
| Post 404                       | `public, max-age=60, s-maxage=60`     | absorbs QID-enumeration probes at the edge; other errors stay uncacheable                            |
| Fingerprinted static assets    | `public, max-age=31536000, immutable` | the URL changes whenever the content does                                                            |
| `/api/v1` group                | `Cache-Control: no-store`             | dynamic payloads, including one-time OAuth state, must never be shared-cached; handlers may override |

- **`public`** allows shared caches; **`max-age`** is the browser lifetime; **`s-maxage`** overrides it for shared caches only.
- **No `stale-while-revalidate`.** `s-maxage` implies `proxy-revalidate`, so shared caches must not serve stale; Cloudflare revalidates synchronously (`EXPIRED`). Enabling SWR would require dropping `s-maxage` for an Edge Cache TTL whose free-tier minimum is 2 hours, conflicting with the one-hour propagation target.
- **`immutable` appears only on fingerprinted static assets**, never on HTML or raw: their URLs do not change on release and posts can be deleted, so `immutable` would hide a deletion from the browser.
- **`If-None-Match` beats `If-Modified-Since`**, so a stale `Last-Modified` cannot cause a wrong `304`; matching is strong, accepts a list, `*`, and a leading `W/`, and never emits weak validators.

### Who handles the 304

| Situation                                     | Handler                                                                                                |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| CDN edge hit, browser revalidates             | **Cloudflare** answers `304` from its stored ETag; the origin never sees the request                   |
| CDN copy past TTL, revalidates against origin | **Gin handler** compares `If-None-Match` against the render-cache ETag; a match returns a bodyless 304 |
| No CDN                                        | **Gin handler**, same path                                                                             |

On a hit the handler skips goldmark and bluemonday; a miss fills the cache. Caddy neither generates nor compares ETags, and `304` responses are bodyless and uncompressed.

## CDN caching and the purge contract

Cloudflare's free tier supplies unlimited bandwidth, unmetered DDoS protection for a 2-core origin behind 3 Mbps, and a global anycast edge; the 100k/day limit applies to Workers, which markpost does not use. Lock-in is near-zero: Cloudflare is a DNS-reachable reverse proxy, no proprietary API is embedded, and `[cloudflare]` is optional. Onboarding, SSL mode, and IP relay are in [cloudflare.md](cloudflare.md).

**Purge API.** Every plan offers all purge methods; the free-tier limit is a per-account token bucket of 5 requests/minute, capacity 25, 100 operations per request, with documented latency under 150 ms globally. Deletion uses purge by cache-tag: one `POST /zones/{zone}/purge_cache` with `{"tags":["post-<qid>"]}`. At a hypothetical 3 000 deletions/day (~2/minute) this stays far below the ceiling. "Purge everything" is rejected because it re-origins every cached post at once — a thundering herd; a by-URL fallback exists.

**Best-effort and asynchronous.** The delete handler removes the origin render-cache entry synchronously, then enqueues the purge on a background goroutine through the `Purger` interface (`internal/service/post/purger.go`): `cloudflarePurger` when `api_token` and `zone_id` are configured, `noopPurger` otherwise. The QID is sanitized, failures are logged and swallowed with no retry, and the purge runs on a detached 15-second context. Deletion is immediate at the origin, near-immediate at the CDN (<150 ms), and at most 5 minutes stale at the browser.

**Metrics.** The origin exports `markpost.render_cache.hit_total`/`miss_total` and `markpost.cdn.purge_success_total`/`failure_total`/`skipped_total`; Cloudflare reports the edge view in `CF-Cache-Status`. A healthy state is a high origin hit rate over a small origin volume, because an edge `HIT` never reaches the origin; `MISS`/`EXPIRED` means a POP fetched and the origin hit/miss split decides whether a render happened; `DYNAMIC`/`BYPASS` marks uncached traffic (the `no-store` API group, authenticated pages). Climbing `purge_skipped_total` alone is the expected self-hosted picture without Cloudflare; a purge success followed by edge `MISS`/`EXPIRED` on the next fetch shows the deletion propagating.

## Deletion and invalidation

Deletion endpoints are `DELETE /api/v1/posts/:id` (JWT owner) and `DELETE /api/v1/admin/posts/:id` (admin). `DeletePostByQID(ctx, qid, ownerID)` removes the DB row (owner-scoped when `ownerID > 0`, unconstrained for admin; `ErrNotFound` when nothing matched), removes both render-cache entries synchronously, and enqueues the purge. The ristretto wrapper's `Delete` calls `cache.Wait()`, so a pending buffered `Set` cannot re-admit the entry after deletion.

`PruneExpired` removes DB rows and origin cache entries (the repository returns the pruned QIDs) but does not purge: stale-but-harmless delivery of expired content is accepted, and prune volume could be large; CDN copies linger up to their one-hour TTL.

## Release-window analysis

A release restarts the process and clears the in-memory cache, so every post whose CDN copy revalidates afterwards misses and renders fresh. CDN copies revalidate lazily on their own TTL schedules, set when each copy was filled or verified rather than at release, so revalidations spread across the hour after release and many POPs stagger even one post's copies. Worst case — 1,000,000 cached posts revalidating within an hour — is ~278 req/s ≈ 42% of two cores; real active populations are far smaller, so 42% is a ceiling. A hot post revalidating from many POPs at once is what `singleflight` defeats: fifty concurrent revalidations collapse to one render. A low-traffic deploy window remains a free lever.

## Self-hosting compatibility

| Tier                | Components                                                                                                                                                                                                                                       | Self-hosted behavior                                                                                                                    |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------- |
| In-image, always on | Caddy `encode`, CSS and JS externalization plus minify plus `go:embed`, HTML minify, HTTP cache headers with ETag/304, Postgres pool/lz4/GUC tuning, singleflight plus ristretto, rate limiters, delete endpoints plus origin cache invalidation | Pure code; ships in the image with zero configuration                                                                                   |
| External, optional  | Cloudflare CDN, B2/WAL backup                                                                                                                                                                                                                    | Operational layers in front of or behind the image; use, ignore, or substitute equivalents; nothing in application code references them |

A CDN is recommended, not required; self-hosted instances on fatter pipes run without one. The render cache has `[render] enabled` and a tunable size, no SaaS-specific value appears in `config.go` or `config.example.toml`, and deployment modes differ only in Caddyfile, DNS, and the optional `[cloudflare]` section; the Go binary is identical. Topology: [cloudflare.md](cloudflare.md); backup: [backup.md](backup.md).

## Compression and page weight

Under 3 Mbps / 1 TB, byte reduction dominates CPU optimization. The body is capped by `[post] body_max_bytes` (262144 in the production template, 32768 default); live measurements are in `scripts/loadtest/CAPACITY_REPORT.md`.

### HTTP compression

`encode zstd gzip` lives in the `markpost_site` snippet of `docker/caddy/core`, which every environment's Caddyfile imports; Caddy selects per request from `Accept-Encoding`.

- **zstd** matches or beats gzip's ratio at ~3× the speed and typically produces 5–10% smaller text and HTML output at the same CPU cost.
- **gzip** is the universal fallback for clients that do not advertise zstd.
- **brotli** and **server-side precompression** are rejected: brotli needs a non-default Caddy build for marginal gain, and precompression only helps static assets — the fingerprinted assets are small and already immutable-cached — while dynamic HTML and raw responses cannot be precompressed.

`Vary: Accept-Encoding` (set by Caddy when compressing, explicitly by the handler otherwise) keeps gzip and zstd variants in separate cache entries; `304` responses have no body and are not compressed. When Caddy compresses, it appends the negotiated encoding to the strong ETag (`"<hash>-gzip"` or `"<hash>-zstd"`); the origin emits the bare hash, responses below Caddy's compression threshold keep it, and `If-None-Match` revalidates to `304` with either form (the `304` itself carries the bare form).

### CSS and JS externalization, minification, and fingerprinting

Three page assets are built ahead of time and embedded: `backend/templates/post.css` becomes `/static/post.<hash>.css`, `backend/templates/email.js` (which sizes the email frame and shows its time in the viewer's zone) becomes `/static/email.<hash>.js`, and `backend/templates/markpost.svg` (the mark, the pages' brand image and favicon) becomes `/static/markpost.<hash>.svg`. `backend/cmd/buildcss`, run by `go generate ./internal/web`, minifies the CSS and JavaScript with `github.com/tdewolff/minify/v2` (pure Go, no Node toolchain) and keeps the SVG as written, hashes the bytes — trailing newline included — with `xxhash64`, writes the fingerprinted files under `backend/internal/web/`, generates `csshash.go`, `jshash.go` and `iconhash.go` exposing `CSSHash`, `JSHash` and `IconHash` with `go:embed` byte accessors, and removes stale old-hash files.

The templates reference `/static/post.{{.CSSHash}}.css`, `/static/email.{{.JSHash}}.js` and `/static/markpost.{{.IconHash}}.svg`. A content change hashes differently, producing a new filename and URL; every browser fetches the new asset, and `Cache-Control: public, max-age=31536000, immutable` is strictly correct because the URL changes with the content. The HTML's one-hour CDN TTL rotates to the new shell naturally, because the changed href alters the rendered HTML, which the output-hashing ETag captures; static assets need no purge API because the URL is the version.

The `StaticAsset` handler (`internal/api/rest/v1/static.go`) serves the embedded bytes at `GET /static/:filename` with the immutable cache header, returning 404 for any other filename. There is no filesystem dependency at runtime, so behavior is identical in every deployment context.

### HTML minification at render time

The rendered Markdown HTML is minified with `tdewolff/minify`'s HTML minifier inside the render pipeline (`internal/service/post/post.go`): the minifier is constructed once in `NewService` alongside the goldmark instance and bluemonday policy and reused across goroutines. The minified HTML is what gets stored in the render cache and hashed for the ETag, so the ETag and the served bytes are always consistent. Minification strips whitespace, comments, and redundant tags from the shell; the already-sanitized body is safe to minify.
