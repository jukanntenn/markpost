# RFC: One Caddyfile routing core and drift gates for deployment configuration

Status: proposed

English | [中文](2026-12-13-caddyfile-core-and-config-drift-gates.zh.md)

## Problem

One runtime topology — the Caddy-plus-Go container beside a Postgres sibling over a Unix socket — is described by several configuration files aimed at different audiences, and everything those files share is copied rather than referenced.

Five Caddyfiles carry the same ~40-line routing core: the image default `docker/Caddyfile`, its TLS variant `docker/Caddyfile.local` (mounted by e2e, local acceptance, and the load test), and the deploy templates `devops/ansible/templates/Caddyfile.dev`, `Caddyfile.staging`, and `Caddyfile.production.j2`. The dev and staging templates differ in one comment line; the production template repeats its reverse_proxy block five times. The compose family repeats the same way: four of its six files (`devops/ansible/templates/docker-compose.yml.j2`, `devops/docker-compose.yml`, `docker/docker-compose.local.yml`, `scripts/loadtest/capacity/docker-compose.yml`) carry the same five-GUC Postgres tuning set — values agreeing, flag ordering not — and the log-rotation cap and socket healthcheck recur in the same copy-paste fashion.

The copies are inconsistent where they promise sameness. Every deployed Caddyfile sets the `X-Content-Type-Options` and `Referrer-Policy` response headers; the image default and its TLS variant do not, so e2e, local acceptance, and the load test exercise an edge without the headers production serves. A comment in `docker/Caddyfile.local` points at a template path that does not exist. Nothing compares the family: prek validates that each compose file parses and that each deploy template renders, but no gate asserts that files describing the same shape stay equivalent. A change to shared behavior — a new proxy path, a cache-policy change, a GUC retune — means manual copies into up to six files with nothing keeping them consistent.

## Proposal

Two answers, matched to what each family actually shares.

**Caddyfile: one core, referenced.** Caddyfile snippets — named blocks defined once and imported by name, parameterized by positional arguments — are Caddy's built-in mechanism for sharing definitions. A new `docker/caddy/core` holds every shared definition as a snippet: the plain reverse_proxy, the XFF-aware variant used behind the host gateway, the five route handles (`/api/v1/*`, `/static/*`, `/swagger/*`, `/mpk-*`, `/p-*`), static-file serving with its cache policy, the branded 404 page, and logging. The core references container-internal paths only (`127.0.0.1:7330`, `/app/frontend`), so it is identical in every environment. `docker/Dockerfile` bakes it at `/etc/caddy/core` — one added COPY line on the [single multi-arch image](../../implemented/process/2026-06-06-single-multi-arch-image-with-caddy.md).

Every concrete Caddyfile becomes a wrapper holding only global options, `import core`, and one site block that picks behavior by snippet argument: `import markpost_site backend markpost_static` for plain HTTP, `import markpost_site backend_xff markpost_static_cdn` for production, whose Jinja wrapper interpolates the loopback-published port. `import core` resolves relative to the importing file, so a wrapper mounted over `/etc/caddy/Caddyfile` picks up the baked core unchanged: ansible's mount points, the compose volume lists, and the playbook tasks stay as they are, and the runtime topology is untouched — production TLS stays on the host gateway per [the shared-gateway design](../../implemented/process/2026-08-23-origin-port-443-shared-gateway.md). The dev and staging templates merge into a single `Caddyfile.plain`. The security headers move into the shared snippet, so the image default, e2e, acceptance, and every deployed environment serve the same headers.

**Compose: keep the forks, gate the shape.** The compose family's differences are deliberate per audience — a self-contained quickstart, an ephemeral acceptance stack, a rate-limit-relaxed e2e stack, a resource-capped load test — so the shared parts are not factored out; they are asserted. A new check enforces, on the files that promise the production shape: the same five-GUC set and values (tuning rationale in [postgres tuning](../../../../specs/backend/postgres-tuning.md)), the same `postgres:17-alpine` pin, the same log-rotation cap, and a `pg_isready` healthcheck through the shared socket wherever the socket volume is used. Files that intentionally differ — the quickstart `docker/docker-compose.yml` and `e2e/docker-compose.yml`, both running image-default Postgres tuning — are registered by name as exemptions; the exemption list is the record of intended divergence.

**Deploy-time gates and audit.** The compose template task gains `validate: docker compose -f %s config -q`, and the production host-gateway site block gains `caddy validate --config %s --adapter caddyfile`. Each runs against the rendered file on the target host before it replaces the live one; a failed validation fails the task and leaves the destination untouched. The container Caddyfile takes no ansible-side validator — deploy hosts run no caddy binary outside the container, and container start plus compose `wait: true` is the gate there. `ansible-playbook devops/ansible/deploy.yml --check --diff` renders every template against the live files and reports any out-of-band edit as a diff.

Scope also covers the stale comment in `docker/Caddyfile.local`, the deployment-doc references to the acceptance compose and the TLS table, and the stray empty `scripts/docker/Caddyfile.local/` directory — a Docker-created artifact of a bind mount whose source is missing.

## Gate inventory

All gates are prek hooks in the root `prek.toml`, so the CI lint job's single `prek run --all-files` step runs them all.

- **Caddyfile format** — `caddy fmt` with no flag exits 1 on unformatted input (Caddy ≥ 2.6.3; the image pins 2.9.1), so it is the check; the existing hook keeps `--overwrite` as the fixer. The gate enumerates the core and every wrapper by hand. The Jinja wrapper is exempt: a formatter reflows Jinja tags into output the renderer produces wrong.
- **Caddyfile validity** — `caddy validate --adapter caddyfile` per wrapper, staged beside the core so the import resolves. Validate adapts and provisions offline, binds no listener, contacts no network.
- **Caddyfile equivalence** — `docker/Caddyfile` and the rendered `Caddyfile.plain` describe the same site, so their `caddy adapt` JSON must be byte-identical. Adapt output is deterministic — comments, imports, and snippets resolved, keys sorted — and both variants are adapted under the same filename because the output embeds the source path in the file server's hide list.
- **Compose parse** — the existing `docker compose config -q` hook extends to `e2e/docker-compose.yml` and the load-test stack; the Jinja render scenarios additionally pass each rendered compose through `docker compose config -q`.
- **Compose shape** — the check above, with unit tests, following the pattern of the existing `scripts/check-ansible-templates.py` and its test.

## Alternatives considered

**Compose `include`/`extends` unification.** The quickstart compose is a user-facing artifact whose contract is to stand alone; cross-file references break that. Acceptance, e2e, and the load test each start through explicit `-f` paths and would have to carry the referenced files along. `extends` does not import volumes and merges sequences by appending, which collides with the family's deliberate differences (ephemeral acceptance keeps no data volume; e2e runs image-default tuning; the load test pins resource limits). The deploy template already parameterizes the production shape through Jinja conditionals, so a second parameterization layer adds rules without removing a copy. Where forks are intentional, the honest mechanism is asserting the shared shape, not eliminating the forks.

**A generator with projections for the Caddyfile family.** One source rendered into every Caddyfile. Caddy resolves shared definitions at parse time, so the projection step buys nothing; generated outputs reintroduce exactly the failure being removed — copies drifting from their source — and the no-hand-edits rule on generated files would close the hotfix path operators have today.

**One Caddyfile parameterized by `{$ENV}` variables.** Caddyfile env placeholders resolve from the adapting process's environment and expand to the empty string when unset, so a wiring mistake becomes a silently broken site instead of a loud error. The family's forks are also structural — TLS, site addresses, XFF handling — not merely values.

**Copies plus gates for the Caddyfile family too.** Gates detect drift after it happens; importing a shared core removes the possibility. The routing core sets security headers and cache policy — behavior where silent divergence between copies is a defect, not a style issue.

## Acceptance criteria

- No routing directive exists outside `docker/caddy/core`; every concrete Caddyfile is a wrapper holding only global options, `import core`, and one site block.
- One edit to a shared routing behavior — adding a proxy path — lands in `docker/caddy/core` alone and reaches the image default, e2e, local acceptance, and all three deployed environments.
- A response from the local acceptance stack carries the same security headers as one from production.
- Injected drift fails loudly, locally and in CI: an unformatted wrapper fails the format gate; a broken import fails validate; dropping the header snippet fails the equivalence gate; a one-character GUC edit in one compose file fails the shape gate.
- All six compose files pass `docker compose config -q`, and so does every rendered deploy scenario.
- A deliberately broken compose template fails the playbook's validate task with the destination file unchanged.
- The deployed file set and runtime topology are unchanged: same remote paths, same ports, same TLS placement.

## Risks

- Shared routing now ships inside the image: an edge hotfix that rides a Caddyfile edit alone requires an image build. Production's pinned image must advance in the same change as any wrapper needing a new snippet, or the deploy fails at container start — compose `wait: true` catches it within the deploy run, but later than a pre-push gate would.
- The repository-side gates see the repository's core; they cannot see a deployed wrapper racing a pinned older image. That residual window is accepted: it fails the deploy loudly, and its blast radius matches today's bad-mounted-Caddyfile failure.
- `caddy fmt` is lexical and handles one file at a time, so the gate's file list must gain every future wrapper; a wrapper added without a list entry escapes the format gate.
- The equivalence gate depends on `caddy adapt` output staying deterministic across versions. A Caddy upgrade can turn the gate red through an intentional render change; the response is to re-baseline under the new version, which makes the gate version-sensitive by design.
- The shape gate hard-codes today's production tuning as the standard, so a legitimate retune touches the gate too — one more file per retune, accepted for the loud signal.
- CI gains a caddy install step (workflow change, ask-first). The gates skip gracefully where caddy is absent, so dropping the install degrades CI to unguarded rather than failing hard.
