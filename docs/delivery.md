# Delivery

English | [中文](delivery.zh.md)

When a post is created, markpost notifies each enabled delivery channel whose keyword filter matches with a Feishu interactive card. Delivery is best-effort, at-least-once, persisted in PostgreSQL, and bounded by a 40-minute wall. Rationale: [the delivery queue RFC](../.agents/rfcs/implemented/architecture/2026-07-10-persistent-best-effort-delivery-queue.md); [keyword-filter.md](keyword-filter.md); [email-posts.md](email-posts.md); [metrics.md](metrics.md); [observability.md](observability.md).

## Product semantics

- **Trigger:** post creation only (`CreatePost`); no update- or deletion-triggered delivery, and posts are immutable.
- **Target:** Feishu webhook URLs (`ChannelKindFeishu`).
- **Best-effort, not guaranteed.** The contract is "try hard within a bounded window" (the 40-minute expiry wall), not "deliver exactly once." A notification that cannot reach Feishu after the retry sequence is recorded as `failed` and shown to the user, not retried forever.
- **Latency is acceptable.** Seconds-to-minutes delay is fine, permitting persistence plus scheduled retry rather than synchronous send.

## Status and queue tables

### The `Status` enum

Both tables share `Status`, a Go `int8` mapped to `smallint`. Pending is 0 so the database default lands on pending. There is no native ENUM column: a new state is a new constant with no schema change, and the numeric mapping is append-only forever — inserting a state mid-sequence would renumber later states and corrupt rows.

| Status      | Value | Meaning                  | When                                        |
| ----------- | ----- | ------------------------ | ------------------------------------------- |
| `pending`   | 0     | awaiting or mid-delivery | initial; in-flight                          |
| `delivered` | 1     | a send succeeded         | any attempt succeeds                        |
| `failed`    | 2     | retry sequence exhausted | sequence exhausted or a non-retryable error |
| `expired`   | 3     | expiry wall passed       | `pending` and `created_at + wall < now`     |

### `delivery_attempts` (hot queue)

A row lives only while delivery is in progress, at most 40 minutes. Any terminal state archives the row to `delivery_history` and deletes it in the same transaction (`ArchiveAndDelete`), so steady-state rows are bounded by the wall window (~280,000 rows ≈ 22 MB at 116 jobs/s).

`user_id` is the only denormalized column: derivable through `post_id`, it is kept because the scheduler and history queries filter by user and avoiding a join on the hot path is deliberate. FKs to `users`, `posts`, and `delivery_channels` all use `ON DELETE CASCADE`; the cascade is safe because an attempt lives at most 40 minutes, so deleting a parent touches a small bounded set. No post body or title snapshot is stored: posts outlive the attempt by 7-day retention, so the worker does a primary-key lookup at delivery time and rows stay narrow (~80 bytes).

### `delivery_history` (cold archive)

`delivery_history` is the cold, user-facing terminal record retained for the history window. `user_id`, `post_id`, and `channel_id` are nullable with `ON DELETE SET NULL`: a user's 7-day history can hold millions of rows, so cascading a user deletion would burst dead tuples inside one transaction; `SET NULL` preserves the row and the UI renders the localized deleted-user, deleted-post, or deleted-channel placeholder.

History is strictly normalized: titles, channel names, and usernames are joined at read time, while the row records `status`, `last_error`, `error_category`, and `created_at`. `error_category` holds the send-failure category for failed rows and is empty for delivered and expired rows. At ~60 bytes per row and ~70 million rows over 7 days, the table is ~4.2 GB.

The repository exposes paginated history with user, channel, status, and error-category filters, per-channel latest, daily stats, current-day counts, week-over-week delta, and the locked-channel query (all failures or >50% failure in 24 hours).

## Index design and table tuning

The claim query is `WHERE status = 0 AND next_at <= ? ORDER BY next_at`. GORM tags cannot express partial indexes or storage options, so migrations declare them.

- **`idx_da_pending`** on `delivery_attempts (next_at) WHERE status = 0` keeps the index tiny and cooperates with HOT updates: a status-transition UPDATE changes `next_at` (the reservation bump) but leaves the partial predicate, so the row leaves the index rather than being re-indexed in place.
- **`idx_dh_user_channel_created`** on `delivery_history (user_id, channel_id, created_at DESC)` leads with the always-present user equality, then the optional channel equality, and trails `created_at DESC` for the ordered page. **`idx_dh_created`** on `(created_at DESC)` serves the admin all-history view that has no user predicate and cannot use the composite; **`idx_dh_error_category`** supports the admin error-category filter.
- **Reloptions:** `delivery_attempts` uses `fillfactor = 90` for same-page HOT updates plus aggressive autovacuum (`autovacuum_vacuum_scale_factor = 0.05`, `autovacuum_vacuum_threshold = 1000`, `autovacuum_analyze_scale_factor = 0.02`, `autovacuum_analyze_threshold = 1000`); append-only `delivery_history` uses `fillfactor = 100` for full packing.

## Retention

`delivery_history` retention is per row: a user's `retention_days` overrides `[delivery] history_retention` (default `168h`); `0` keeps forever and NULL inherits the global window. Rows orphaned by user deletion (`user_id` NULL) use the global window, so the sweep joins `users` with a LEFT JOIN. The sweep deletes in batches with a subquery `LIMIT` loop; the server runs it daily on `[retention].schedule` (`internal/jobs/retention.go`), and the `prune-delivery-history` CLI subcommand runs the same pass on demand. History is append-only, so the DELETE never contends with updates. `delivery_attempts` has no centralized sweep: each terminal operation deletes its own row, distributing cleanup without a large dead-tuple burst.

## Capacity envelope

The hardware envelope is 2 cores / 2 GB / 3 Mbps. Worst-case load is 10,000 users at 1000 posts/day each, or ~116 posts/s sustained. Delivery is I/O-bound: at 116 jobs/s the subsystem (filter, DB writes, HTTP fan-out) costs under 7% of two cores, and the keyword filter compiles and matches a 256-byte title in ~1.6 µs. A single goroutine at a 300 ms response tops out near 3 jobs/s, two orders below the ceiling; a bounded buffer would fill and drop.

## Three layers

| Layer       | Responsibility                                                  | Mechanism                                              | Why                                                    |
| ----------- | --------------------------------------------------------------- | ------------------------------------------------------ | ------------------------------------------------------ |
| Persistence | survive restart; keep pending work                              | `delivery_attempts` table                              | persistence belongs to the database, not a worker pool |
| Scheduling  | scan due tasks; claim without double-delivery; enforce the wall | 1-second Go ticker plus `FOR UPDATE SKIP LOCKED` claim | simple polling needs no broker                         |
| Concurrency | issue bounded parallel Feishu HTTP calls                        | pond v2 worker pool                                    | bounds outbound rate and bandwidth                     |

The pool is `github.com/alitto/pond/v2` with `WithQueueSize(queue_size)` and `WithNonBlocking(true)`. When the queue is full `pool.Go` returns `ErrQueueFull`; the task is dropped with a log line and the attempt stays claimed until its `next_at` reservation elapses, when the next tick re-claims it. The pool provides graceful drain (`StopAndWait`) and panic recovery.

## Enqueue path

Enqueue runs synchronously inside `CreatePost` after the post row exists: load the author's channels, keep enabled ones, compile the keyword filter and match the post title, and insert one pending attempt per matching channel with `next_at = now` and `attempts = 0`. The filter runs before persistence, so only matching channels produce rows; a channel whose expression fails to compile is skipped with a log line. `Dispatcher.Enqueue` is best-effort and never returns an error: any failure (channel list, compile, batch insert) is logged and swallowed so delivery can never fail post creation. Success bumps `markpost.delivery.pending` by the number of inserted rows.

## Scheduler and claim

One goroutine ticks every `[delivery] scan_interval` (default 1 s) and runs the expiry-wall sweep, then the claim. Both are batched at 64 rows and use the subquery-`LIMIT` form (`WHERE id IN (SELECT ... LIMIT N)`), because PostgreSQL does not accept `LIMIT` directly on UPDATE or DELETE. Batching bounds lock scope and dead-tuple volume per statement when a large pending backlog accumulates during an upstream outage.

The expiry sweep transitions pending rows whose `created_at` is older than the wall to expired, archives each returned row as expired, and loops until a batch returns short; each archived row decrements the pending metric. The claim advances `next_at` to `now + request_timeout + 500 ms` (the `claimReserveBuffer` constant) for up to 64 due rows selected with `ORDER BY next_at` and `FOR UPDATE SKIP LOCKED`, then submits each row to the pool. `SKIP LOCKED` lets concurrent claimers or overlapping ticks take disjoint row sets instead of blocking. The reservation prevents double claims: advancing `next_at` past the request timeout hides in-flight rows from the next tick, and if a worker dies mid-delivery the reservation elapses and the row becomes re-claimable. There is no `running` state; in-flight deduplication rests on `next_at` alone.

## Worker execution

`execute` observes enqueue-to-dispatch latency (`markpost.delivery.duration`) from the persisted `created_at`, fetches the post by primary key and the channel by ID and user, and calls the sender. A successful send archives the attempt as delivered with empty `last_error` and `error_category`, decrements pending, and increments `markpost.delivery.dispatched_total`. A send or lookup error goes to `handleSendError`. `PostDeliveryService` builds the Feishu card and calls `FeishuClient`, which applies the configured request timeout and classifies non-2xx responses and Feishu business codes into `DeliveryError` categories. `SendTest` sends a fixed diagnostic card without publishing a post; it is fire-and-forget and never enters the queue or writes history.

`ArchiveAndDelete` is one transaction: insert the history row (copying `created_at` and failure fields) and delete the attempt row, so terminal history and removal are atomic.

**Webhook URL security.** `webhook_url` is a user-controlled server-side request target. Channel create and update on both user and admin paths run `ValidateChannelSSRF`: http/https only; the host must not be a private, loopback, link-local (including cloud metadata 169.254.0.0/16), unspecified, or multicast address; every DNS-resolved address must pass the same check, defeating DNS rebinding. Violations return `webhook_url_forbidden` (422).

## Retry, backoff, and the expiry wall

### Backoff sequence

The retry sequence is hardcoded in `internal/service/delivery/backoff.go`: 1 m, 5 m, 10 m, 20 m. Each entry is the delay after a failed attempt; the first attempt happens immediately on claim. `NextBackoff(attempts)` returns the delay before the next attempt, or `ok = false` once the count covers the sequence. Worst case is 1 immediate attempt plus 4 retries = 5 attempts, exhausting at t = 36 m: attempts at 0, 1 m, 6 m, 16 m, and 36 m. The sequence is hardcoded because the send path has no per-channel retry tuning surface; changing it is a code change plus release.

### Expiry wall

The wall is `round_up_to_10min(sum(sequence))`: 1 + 5 + 10 + 20 = 36 m rounds to 40 m. The 4-minute margin keeps the last retry at 36 m from colliding with the wall. `computeExpiryWall` is a package function; the wall is not operator-tunable. A delivery still pending when `created_at + wall` passes is transitioned to expired by the scheduler sweep.

### Terminal states

`failed` and `expired` are distinct so a user can tell "we tried everything" from "we ran out of time"; with this sequence `expired` matters only when the scheduler is stalled.

### Error classification

`DeliveryError` wraps every send failure with an `ErrorCategory` and a `Retryable` decision; `Error()` and `Unwrap()` forward to the cause so `last_error` text is unchanged. Classification has three consumers: retry policy, the `markpost.delivery.failed_total` category label, and the admin history filter on `delivery_history.error_category`.

| Category                  | Source                                                                            | Retryable | Meaning                                                            |
| ------------------------- | --------------------------------------------------------------------------------- | --------- | ------------------------------------------------------------------ |
| `card_rejected`           | Feishu business code 11246                                                        | no        | card content rejected (e.g. invalid image keys)                    |
| `upstream_client_error`   | HTTP 4xx except 429                                                               | no        | webhook misconfigured or revoked                                   |
| `upstream_server_error`   | HTTP 5xx or 429                                                                   | yes       | upstream fault or rate limit                                       |
| `upstream_business_error` | any other non-zero Feishu code                                                    | yes       | unrecognized code; conservative default                            |
| `network`                 | DNS, timeout, connection refused, response read failure                           | yes       | request never completed                                            |
| `internal`                | post/channel fetch, payload marshal, request construction, email reader or lookup | mixed     | fetch failures retryable; marshal, request, and email failures not |

Only Feishu code 11246 is non-retryable among business codes; every other code defaults to retryable so an eventually-succeedable message is not dropped. `internal` is retryable by default — the worker's post and channel fetch errors carry no `DeliveryError` and fall back to retry — but payload marshal, request construction, and the email reader or lookup behind an email card use `CategoryInternal` with `retryable = false`, so a missing reader or unreadable stored row fails fast.

`handleSendError` increments the attempt count, truncates `last_error` to 200 bytes, and classifies the error (default `internal`, retryable). If the sequence is exhausted (`NextBackoff(nextAttempts - 1)` not ok) or the error is non-retryable, the attempt is archived as failed with the category, pending is decremented, and the failed counter increments with the category label. Otherwise the attempt is marked for retry with the new count, error text, and `next_at = now + backoff`. Fail-fast keeps a rejected card from occupying the queue for 36 minutes. Delivered and expired rows carry an empty category.

## Crash recovery and delivery contract

All pending state lives in `delivery_attempts`, not process memory. A restart re-runs the scheduler, which re-claims every pending row with `next_at <= now`; the only work lost on crash is an in-flight HTTP call that had not returned, and that row is re-claimed on the next tick. Graceful shutdown (`Dispatcher.Stop`) closes the scheduler and drains the pool with `StopAndWait`; in-flight sends either complete and archive or exit and are re-claimed after restart.

Delivery is at-least-once, not exactly-once. A worker may crash between a successful Feishu send and the `ArchiveAndDelete` commit; the row is still pending on restart, the scheduler re-claims it, and Feishu receives a duplicate card. Feishu webhooks tolerate occasional duplicates and the card content is idempotent; exactly-once would need a transactional outbox or a dedup table keyed by an idempotency key, adding a write to the hot path of every delivery.

## Metrics

The dispatcher records through an opt-in `Metrics` interface (`WithMetrics`); `cmd/server/main.go` wires it to the OTel instruments:

- `markpost.delivery.pending` — an `Int64UpDownCounter`; +N on enqueue and −1 per terminal transition.
- `markpost.delivery.dispatched_total` — counter per successful send.
- `markpost.delivery.failed_total` — counter with the error-category label per failed attempt.
- `markpost.delivery.duration` — histogram in seconds of enqueue-to-dispatch latency (from persisted `created_at`), observed on every dispatch attempt including retries; buckets span 0.1 s to 3600 s to cover the 36 m retry tail and 40 m wall.

## Configuration

`[delivery]` defaults live in `backend/config.example.toml`: `body_preview_chars = 200`, `request_timeout = "5s"`, `workers = 32`, `queue_size = 1024`, `scan_interval = "1s"`, `history_retention = "168h"`. The retry sequence and expiry wall are hardcoded in `backoff.go`. `workers = 32` covers 116 jobs/s at a 300 ms response (32 / 0.3 ≈ 106/s); `queue_size = 1024` adds burst headroom; `scan_interval = 1s` balances latency against one indexed query/s; `history_retention = 168h` matches post retention so the join finds a live post. Values are env-mapped under `MARKPOST_DELIVERY__*`.
