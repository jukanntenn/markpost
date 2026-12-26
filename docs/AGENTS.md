# AGENTS.md — The documentation standard

This file defines tiers, reference-page scope, writing rules, and budgets; [docs/i18n/README.md](i18n/README.md) owns pairing. Use [documenting](../.agents/skills/documenting/SKILL.md) for placement and [editing-prose](../.agents/skills/editing-prose/SKILL.md) for editorial judgment.

## The tier taxonomy: one home per fact

Each fact has one home: the tier whose job it is; elsewhere, link there.

| Tier                                                                                                         | Job                                                                                         | Does NOT belong there                                                         |
| ------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------- |
| `README.md` pair                                                                                             | User-facing product docs                                                                    | Procedures, rationale                                                         |
| Root `AGENTS.md`                                                                                             | Standing orders an agent needs in every session, linking homes                              | Stories, worked examples, restated rules                                      |
| Subtree `AGENTS.md` (`backend/`, `frontend/`, `e2e/`, `cli/`, `mcp/`, this file)                             | Orders specific to that subtree                                                             | Repo-wide rules the root file already carries                                 |
| [README.md](README.md)                                                                                       | The docs index: one row per reference page and the facts it owns                            | The facts themselves                                                          |
| [architecture.md](architecture.md)                                                                           | Ordered map: components, boundaries, where new behavior goes; read before changing the tree | Per-domain detail, decision rationale                                         |
| Reference pages (`docs/*.md`, e.g. [auth.md](auth.md), [delivery.md](delivery.md))                           | Current-state design reference for one subsystem                                            | Procedures, rationale, source restatement                                     |
| [core-guidelines.md](core-guidelines.md)                                                                     | Behavioral and coding rules the agent gets wrong without being told                         | Product or runtime contracts                                                  |
| [development.md](development.md), [testing.md](testing.md)                                                   | Contributor setup, daily workflow, and the test tiers                                       | Runtime rationale, command lists that drift from `package.json` / `prek.toml` |
| Operation guides ([deployment.md](deployment.md), [backup.md](backup.md), [monitoring.md](monitoring.md), …) | Operator and integration procedures                                                         | System facts a reference page owns                                            |
| [cookbook/](cookbook/responding-to-pr-review-on-a-stack.md)                                                  | Step-by-step how-tos with observable verify steps                                           | Design rationale                                                              |
| [metrics.md](metrics.md)                                                                                     | Generated metric inventory (`backend/tools/metricsdoc`)                                     | Hand edits                                                                    |
| [i18n/](i18n/README.md)                                                                                      | Pairing contract, translation rules, terminology, style samples                             | Product facts                                                                 |
| `.agents/rfcs/**`                                                                                            | Decision records: the why, alternatives, consequences                                       | Current-state contracts                                                       |
| `.agents/skills/`                                                                                            | Reusable workflows                                                                          | Product and runtime contracts                                                 |
| `CHANGELOG.md`                                                                                               | Release ledger, narrates history by design                                                  | Anything gated                                                                |

Placement: rationale → RFCs; procedures → operator pages or cookbook; contracts → the owning reference page; standing orders → root `AGENTS.md`.

## Reference-page scope

- Classify a page as a tutorial or a reference: a tutorial follows an ordered path to an outcome, a reference defines a lookup scope and current behavior without a teaching sequence.
- A page owns its subject: describe it at the detail its readers need and link the owning page for deeper detail.
- Do not restate source: no directory trees, struct or field dumps, config-key tables, route/DTO catalogs, or copied code. Authoritative sources are `backend/docs/swagger.json` (served at `/swagger` with `debug = true`), `backend/config.example.toml`, `backend/internal/infra/migrations/`, and `frontend/src/app/globals.css`.
- Adding a reference page means adding its row to [README.md](README.md) in the same change.

## Pairing rules

- Every in-scope document is an English + Simplified Chinese pair — `foo.md`, `foo.zh.md`, and `foo.i18n.yaml` — under the [pairing contract](i18n/README.md); pairs update together and re-record with `hdsh pairing record <pair>`.
- Instruction files are English-only and exempt from pairing: every `AGENTS.md` and everything under `.agents/skills/`.
- Archived RFC triplets are frozen and outside the corpus ([archive policy](../.agents/rfcs/archived/AGENTS.md)).

## Writing rules

- Current-state prose: document what is; rationale and history live in RFCs and `CHANGELOG.md`. No dates, PR numbers, or resolved/previously wording.
- Concise titles that name their subject; write directly, naming the exact check, command, type, or behavior.
- One physical line per prose paragraph, enforced by `hdsh docs wrap`; use editor soft-wrap. Code blocks, tables, and list structure keep their formatting.
- Cross-reference by relative Markdown link, never bare prose or a number, so `hdsh docs links` can prove every target and `#fragment` resolves; never cite line numbers; links into a pair use the reader's own locale.
- Files end with exactly one trailing newline.

## Wordcount budgets

`.hdsh/docs.manifest.json` sets standing-doc ceilings; `hdsh docs budgets` rejects excess or missing files.

When the gate goes red:

1. **Relocate** content that belongs in another tier; leave a one-line link if needed.
2. **Condense** content that belongs here but can be shorter.
3. **Raise** the ceiling only when the words need the space; justify the manifest diff in the PR. A too-low ceiling is a budget bug.

Ceilings are guardrails, not targets: keep at least 5% headroom; above target, freeze the ceiling until relocation or condensation brings the page under target. Review governs unbudgeted pages.

## The slop checklist

Hunt duplicately-homed rules, narrated history, implementation-status annotations ("future:", "not yet"), hand-restated catalogs or source code, reasoning transcripts, paragraph walls, emphasis inflation, and one-sided language-pair edits. The [editing-prose](../.agents/skills/editing-prose/SKILL.md) skill owns the full checklist.
