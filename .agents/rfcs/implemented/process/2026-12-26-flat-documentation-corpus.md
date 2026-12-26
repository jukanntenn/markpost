# RFC: The documentation corpus is flat under docs/

Status: implemented

English | [中文](2026-12-26-flat-documentation-corpus.zh.md)

## Problem

Current-state reference lived in a separate `specs/` tree with a hand-maintained `specs/index.md`, beside the `docs/` guides and the standard. The split duplicated the tier definitions in [docs/AGENTS.md](../../../../docs/AGENTS.md), left `specs/` outside the `hdsh docs wrap` and `hdsh docs links` corpus (the standard scope covers `docs/**`, READMEs, RFCs, and skills), and let the index summaries drift — its gate script `scripts/verify_specs_index.py` was deleted with the local harness, so nothing checked completeness. Inside both trees, many pages restated what source already owns (route and DTO catalogs, GORM field tables, config-key tables, copied code, directory trees), carried change history ("Frozen", dated measurements, "added by migration", resolved entries in `KNOWN_ISSUES.md`), and stated facts that had moved — `channels` for `delivery_channels`, `active.en.toml` for `locales/*.toml`, `frontend/tests/` and `pnpm test:e2e` for an `e2e/` workspace, a design system whose components do not exist. Two root files held content with no current home: `PRINCIPLES.md`, a self-declared superseded archive whose rules had migrated only partially into `AGENTS.md` § Conventions, and `KNOWN_ISSUES.md`, one open accepted limitation beside two resolved entries.

## Decision

One flat `docs/` tree owns the current-state corpus, and `specs/` is deleted.

- **Flat reference pages** — one page per subsystem directly under `docs/`: `api`, `auth`, `caching` (with compression), `cli`, `cloudflare`, `configuration`, `database` (schema, DSN, PostgreSQL tuning), `delivery` (queue, scheduler, retry, recovery), `docker`, `email-posts`, `errors`, `frontend`, `keyword-filter`, `localization` (backend messages and frontend locales), `markdown-rendering`, `mcp-server`, `observability`, `rate-limiting`. [docs/README.md](../../../../docs/README.md) is the index, one row per page and the facts it owns; adding a reference page adds its row in the same change.
- **Standing docs** — [docs/AGENTS.md](../../../../docs/AGENTS.md) carries the tier table, reference-page scope (tutorial versus reference; no source restatement; authoritative sources are Swagger, `config.example.toml`, migrations, and `globals.css`), the no-line-number link rule, pairing rules, and budgets. [architecture.md](../../../../docs/architecture.md) absorbs the backend layering; [development.md](../../../../docs/development.md) and [testing.md](../../../../docs/testing.md) own setup and the test tiers; [core-guidelines.md](../../../../docs/core-guidelines.md) holds the nine behavioral rules from `PRINCIPLES.md`; [markdown-rendering.md](../../../../docs/markdown-rendering.md) owns the goldmark and sanitize pipeline and the single-tilde strikethrough limitation from `KNOWN_ISSUES.md`.
- **Current-state only** — every page is rewritten against the code: high-value facts (invariants, cross-file contracts, security rules, failure semantics) corrected and kept; source-restatable material (route and DTO catalogs, field dumps, config tables, copied code, directory trees, external-doc tables, dated measurements) removed; history and revision narrative removed, with rationale linked to RFCs.
- **Operation guides** — [deployment.md](../../../../docs/deployment.md) is unfrozen and owns the multi-environment reference while linking the Cloudflare one-time setup to [deployment-cloudflare.md](../../../../docs/deployment-cloudflare.md); [backup.md](../../../../docs/backup.md) absorbs the disaster-recovery posture; [monitoring.md](../../../../docs/monitoring.md), [email-notifications.md](../../../../docs/email-notifications.md), and [agent-loop-runbook.md](../../../../docs/agent-loop-runbook.md) lose dated and incident narrative while keeping exact procedures, thresholds, and commands.
- **Budget and corpus** — `.hdsh/docs.manifest.json` budgets 42 standing and reference documents, each ceiling keeping headroom; `.hdsh/pairing.manifest.json` drops its `specs/` root because `docs/**` is standard scope. The English corpus falls from about 62k to about 36k words.
- **Related records** — this decision partially supersedes [the Cloudflare deployment guide record](2026-08-22-cloudflare-deployment-guide.md) (the frozen `deployment.md`), [the documentation-gates record](2026-08-21-documentation-gates-and-mrfc-system.md), and [the bilingual-pairs record](2026-08-22-bilingual-documentation-pairs.md) (the `specs/` corpus and its index); those records stay active and carry a cross-link. Inbound links across the RFC tree, `cli/README`, the loadtest READMEs, `AGENTS.md`/`CLAUDE.md`, and the `dev-loop` and `iterating` skills move to the flat paths.

## Alternatives considered

- **Keep `specs/` and rewrite it in place.** Lost: two tier definitions, a manual index no gate checks, and `specs/` outside the wrap and links corpus.
- **Move reference pages under `docs/subsystems/`.** Lost: an extra directory level between the index and each page; the flat layout keeps every reference page beside the index and the operation guides.
- **Keep `PRINCIPLES.md` and `KNOWN_ISSUES.md` as archive and ledger.** Lost: the rules are current authority that belongs in `core-guidelines.md`, the open limitation belongs on the page owning the pipeline, and an archive narrates history the corpus forbids.

## Consequences

Bought: one tier taxonomy and one index; `docs/**` joins the wrap and links gates; every page states current facts, and 42 documents carry ceilings.

Cost: 34 spec pairs and 2 root files are retired, every inbound link is repaired once, and the `specs/` path disappears. The `hdsh adopt`-managed `docs/i18n/` files stay at their adopted bytes because `hdsh adopt verify` pins them.

Verification: `hdsh pairing verify`, `hdsh docs wrap`, `hdsh docs links`, `hdsh docs budgets` (42 documents), `hdsh rfc verify`, `hdsh rfc archive`, and `hdsh adopt verify` pass; `go generate ./...` leaves no drift after the `metricsdoc` template fix, and `golangci-lint run ./tools/metricsdoc/...` is clean.
