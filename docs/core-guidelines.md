# Core guidelines

English | [中文](core-guidelines.zh.md)

Behavioral rules for writing code in this repository. Each is a rule the agent gets wrong without being told; production safety and data integrity outrank every rule here, and against a mere default or style rule, the rule wins. Standing orders live in the root [AGENTS.md](../AGENTS.md); rationale for a decision lives in its RFC.

1. **Ground every conclusion in fact.** Library facts, APIs, and protocols are read from source or docs before acting on them — training data is a blind spot, not a source. Verify conclusions on the ground: `file:line` for logic, Playwright for UI, `docker exec markpost-postgres psql` for data, read-only HTTP against dev for behavior. Pure algorithm or syntax knowledge may use training knowledge.
2. **Defer to community convention.** When a convention or best practice is uncertain, check the authoritative upstream source — the tool's own schema, official documentation, the reference implementation — instead of memory.
3. **Converge before you implement.** A spec or plan must be self-contained, complete, and unambiguous: an executor with no taste can land it mechanically. Resolve every open point before implementing.
4. **Fix the root cause, not the symptom.** Choose the most natural and optimal solution, not a patch over the symptom and not one trapped by the existing implementation; shed legacy and start from zero when the root fix requires it.
5. **Design from first principles.** Derive the design from the business essence and treat every premise as breakable; an elegant scheme beats an inherited one.
6. **Single source of truth.** Each category of information has exactly one authoritative source: schema truth is the embedded migrations in `backend/internal/infra/migrations/`, API truth is the generated Swagger in `backend/docs/`, UI text lives in the locale files, and deploy configuration lives in ansible `group_vars` and templates. The frontend renders; it does not decide.
7. **Naming is part of the API.** If a name does not fit its business meaning, do not force it — brainstorm candidates and let the user choose, to prevent semantic drift.
8. **Degrade gracefully, never silently.** A failure is handled and observably recorded, and never blocks downstream work: a failed delivery lands in delivery history instead of blocking the post, and invalid configuration fails loudly at startup instead of falling back to defaults no one knows about.
9. **Minimal mock, maximal real.** Mock only the request boundary, never the whole service: backend tests run against a real PostgreSQL container, e2e drives the real image through the public URL, and local runs use the same suite as CI.
