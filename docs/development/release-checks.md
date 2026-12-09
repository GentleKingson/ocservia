# Validation and release

Pick the smallest validation target that covers what you changed. Direct `go`, `cargo`, or `npm` commands require `source scripts/env.sh` from the repository root first, and Go checks require a private `0700` `TMPDIR` (handled automatically by `scripts/go-check.sh`).

## Development and delivery

- **Default: Commit / Push `main`**. Complete the smallest local checks covering a routine change, commit directly to `main`, then push directly to `main` with explicit user authorization. The existing Basic CI automatically checks the pushed change set; creating a PR, waiting for PR CI, and merging a PR are not required delivery steps.
- **Optional PR review**. Large refactors, security-sensitive changes, and multi-contributor work may use a PR for review. Creating or merging a PR still requires explicit authorization.
- **CI failure recovery**. Restore `main` with a fix commit or `git revert`; subsequent pushes remain subject to the existing user-authorization boundary. Force push is prohibited.
- **Release boundary**. Direct pushes do not authorize tagging, publication, or deployment. Formal releases retain the same-SHA qualification and human confirmation described in [Release policy](#release-policy).

### Dependency maintenance

- [Dependabot](../../.github/dependabot.yml) checks five independent entries monthly: Go Controller (`/control-plane`), Go Signer (`/signer`), Rust (`/rust`), npm (`/web`), and GitHub Actions (`/`). Ordinary version updates allow only Patch releases within the current Minor version, grouped as `patch-updates` within each entry, with at most one open version-update PR per entry. Ordinary Minor and Major upgrades are not automated.
- GitHub-native Dependabot Security Updates remain independent of the monthly version-update schedule, Patch allowlist, and one-PR limit; security fixes may cross Minor or Major versions, subject to GitHub's separate security-update limits. Do not add blanket dependency ignores or hard-coded version ceilings that block security fixes.
- Manually review Minor upgrades together each quarter. Evaluate Major upgrades and cross-Minor upgrades of `0.x` dependencies explicitly for compatibility and business need. Resolution failures, incompatibilities, and vulnerabilities that cannot be fixed automatically retain the existing failure feedback for manual handling; never automatically relax version constraints to bypass them.
- Preserve npm exact versions and `package-lock.json`, Rust `=x.y.z` requirements and `Cargo.lock`, Go Modules MVS with `go.mod`/`go.sum`, existing GitHub Actions version references and SHA pins, toolchain locks, dependency-integrity checks, and Release Dependency Audit.

## Choose the validation scope

| Scope | Primary entrypoint | Notes |
| --- | --- | --- |
| Fast workspace tests | `make test` | Runs unit tests across Go (`control-plane`, `signer`), Rust (`--lib --bins`), and Web (`npm test`). `make test-go`, `make test-rust`, and `make test-web` select one stack through `scripts/test.sh [go\|rust\|web]`; Go always gets a private temporary directory. `scripts/test.sh go --module control-plane` or `--module signer` selects one Go module and accepts the usual trailing Go test flags. |
| Go (`control-plane`, `signer`) | `scripts/go-check.sh standard [all\|control-plane\|signer]` | `gofmt` checks formatting, `go vet` finds suspicious Go constructs, and `go test -count=1` tests behavior. The module selector defaults to `all`. Use `full` for `-race`; the independent `scripts/transport-boundary-check.sh --go-only` always checks both dependency graphs. |
| Rust | `make rust-check` | `rustfmt` checks formatting and Clippy checks Rust code and idioms with warnings denied. The entrypoint also tests workspace libraries and binaries with all features. |
| Web | `scripts/web-check.sh basic` | Prettier checks formatting, ESLint checks source rules, and `vue-tsc` checks TypeScript and Vue template types. The entrypoint also runs Vitest and builds with Vite. Local `full` adds the [desktop Playwright check](#basic-ci) and requires Chromium and its system dependencies. |
| PostgreSQL 18 smoke | `scripts/database-postgres-smoke.sh` | Starts one disposable PostgreSQL container using the Controller release's pinned image and runs `go test -tags=integration` core smoke checks. |
| Engineering | `make docs-check policy-check hygiene-check`, `scripts/lint.sh source-style` | ShellCheck checks shell files, Ruff checks Python source, and actionlint checks GitHub Actions workflows and their inline shell. The make targets check documentation, repository and process boundaries, fixed sleeps in Go and Rust unit tests, and Go PostgreSQL integration tags. Test volume is informational. |
| Schemas | `scripts/lint.sh contracts` | Buf checks Protobuf formatting and lint rules; Redocly checks OpenAPI. `make lint` combines schema and source style checks. |
| Full local baseline | `make verify` | Includes the Go race detector, basic Web checks, and PostgreSQL smoke. Requires a clean candidate and Docker; set `CONTRACT_BASE_REF` to a prior commit or tag if `origin/main` is not the intended baseline. |

Go PostgreSQL integration tests carry `//go:build integration` so routine `go test ./...` runs stay fast and pure in-memory.

### Command wire contracts

Go's `commandauth.TestStrictWireCommandFixtures` and Rust's `contracts::strict_wire` suite share `testdata/command-strict-wire.json` to keep wire allowlists and descriptors aligned across languages:

```bash
source scripts/env.sh
(cd control-plane && go test -count=1 ./internal/commandauth ./internal/semanticpayload ./internal/privdattestation)
(cd rust && cargo test --locked --lib -p ocservia-contracts -p ocservia-command-authorization -p ocservia-privd-attestation)
```

When intentionally updating wire fixtures, run the Go test with `UPDATE_STRICT_WIRE_FIXTURES=1`, rerun both suites without it, and inspect the diff.

### Basic CI

[Basic CI](../../.github/workflows/ci.yml) reports `Basic CI Result` for each push to `main` and each pull request, without top-level path filters. It calls [Product Checks](../../.github/workflows/checks.yml); [the Bash router](../../scripts/ci-relevance.sh) is the sole source of check selection for automatic `quick` runs. Every run keeps source style, documentation, policy (including repository privilege boundaries), and hygiene checks. Multiple changed files select the union of their checks. Main pushes use SHA-specific concurrency groups so a later push cannot cancel an earlier SHA's selected checks; pull requests cancel superseded runs, and manual Quick runs have their own concurrency group. `Product Checks Result` requires every selected job to succeed and every unselected Quick job to be skipped; `Basic CI Result` requires that reusable workflow to succeed.

The following examples list product checks in addition to the always-on engineering checks:

| Changed input | Automatic Quick product checks |
| --- | --- |
| Markdown documentation, `AGENTS.md`, `CLAUDE.md`, known agent settings, Dependabot configuration, standalone engineering tools | None |
| Known release workflows, release-only build/package/publication scripts, runtime Dockerfiles and ordinary deployment/install/operations files | None; release qualification remains independent |
| Signer source | Signer Go |
| Controller source | Controller Go, plus PostgreSQL smoke; only `internal/api/response.go` response serialization is exempt from smoke |
| Either Go module's dependency files or `go.work` / `go.work.sum` | Both Go modules and PostgreSQL smoke, because workspace dependency selection is shared |
| Rust source/configuration | Rust, including transport and privilege dependency boundaries |
| Web source, Web check entrypoint, cache-credentials action | Web basic |
| Protobuf or cross-language fixtures | Controller Go, Rust, contracts, PostgreSQL smoke |
| OpenAPI | Controller Go, Web basic, contracts, PostgreSQL smoke |
| Generated Go / Rust / Web code | Contracts, PostgreSQL smoke, Controller Go, plus the changed language's checks |
| Web dependency/generation configuration or Node version files | Web basic, contracts, Controller Go, PostgreSQL smoke |
| Database initialization/permission inputs, database smoke entrypoint or shared release metadata | Controller Go and PostgreSQL smoke |
| Go check entrypoint / Go temporary-environment or cache-key helper | Both Go modules; the environment and cache-key helpers also select PostgreSQL smoke |
| Shared generation/schema check entrypoints | Controller Go, Rust, Web basic, contracts, PostgreSQL smoke |
| Global bootstrap/environment/toolchain inputs, Basic workflow/router changes, unknown paths, deletions, renames, empty/failed diffs or invalid/non-ancestor baselines | All groups and both Go modules |

All contract checks retain PostgreSQL smoke because regeneration reaches Controller assembly and persistence. Controller database connections, transactions, authentication persistence, migrations, SQL/sqlc inputs, integration tests, application wiring and unclassified Controller paths retain smoke. Every selected Go job retains the no-Iroh check on both modules, regardless of its unit-test scope. Independent Rust and Go boundary checks remain separate from repository-only policy checks. A contract baseline that cannot be resolved fails the check rather than silently skipping comparison.

Manual `quick` and `full` runs both run every group. Quick uses Web `basic`; full adds the Go race detector and uses Web `full`. Only the full Web job installs Playwright Chromium and its system dependencies. Playwright starts Vite preview for the built Web assets, waits for it to respond, and stops it after the desktop suite. The suite mocks API calls and does not start the Controller. The Compose-based `make e2e` remains a separate acceptance check. Contract comparison uses the PR merge base, the push's previous SHA, or the manually supplied prior ancestor `contract_base_ref`. See [schema sources and compatibility](../reference/stable-contracts.md#schema-sources-and-generation) for the one-time HTTP transition.

[Controller Build Cache](../../.github/workflows/controller-cache.yml) is independent: trusted pushes to `main` that touch its explicit dependency/compiler input list warm only `control`, `transport`, `relay`, and `signer`, natively on `amd64` and `arm64`, serialized per architecture. Inputs include Go module locks, Rust workspace/crate manifests and lockfile, Rust toolchain/Cargo configuration, the four Dockerfiles, Relay's lockfile, `toolchains.lock`, checksums, and the shared cache/build scripts, credentials action and Docker context policy. Ordinary Go/Rust/Web source, tests, Markdown, runtime-only COPY inputs, and installation/operations scripts do not trigger prewarming. The workflow's `paths` list is authoritative.

Cache refresh neither contributes to `Basic CI Result` nor replaces qualified release builds or smoke checks. Release builds still build all seven project images and refresh runtime OS security updates. Cache scopes and compiler cache keys remain unchanged: only the trusted main-push provisioner writes shared Controller BuildKit caches; release builds restore them with the existing bounded no-cache fallback, while cache-only export retries once and requires a successful export. Basic Go/Rust compilation cache saves remain restricted to successful main pushes. Engineering/routing/result jobs, dependency-driven full-group fallbacks, contract-triggered database smoke, both native cache architectures on dependency changes, and independent Full release qualification remain necessary costs.

## Release policy

- **Qualification ([`release-check.yml`](../../.github/workflows/release-check.yml))**: Run manually on `main` for a version (`X.Y.Z` or `X.Y.Z-rc.N`). Supply the prior release tag or the approved baseline commit as `contract_base_ref`. Before any expensive build or audit starts, prepare checks the branch/version and invokes `scripts/ci-tools-check.sh --baseline-only`: the baseline must resolve to a different ancestor commit containing the Protobuf configuration and OpenAPI schema. This reuses `scripts/check-breaking.sh` baseline validation without installing schema tools or running generation; full comparison still runs in Product Checks. Release Check directly calls the full Product Checks on the same candidate SHA; it does not dispatch or depend on a separate Basic CI run. It also requires the dependency audit, native `amd64`/`arm64` Agent package and Controller image builds, native image smoke, and package and asset verification. A successful run records the full-check contract baseline SHA, candidate SHA, version, run attempt, original artifact IDs, and product manifest or archive digests in `release-check.json`.
- **Publication ([`release.yml`](../../.github/workflows/release.yml))**: After Release Check passes for the exact candidate and version, a human confirms and pushes the signed/approved `v*.*.*` tag for that SHA. The publication workflow revalidates eligibility and publishes only the original qualified artifacts, without rebuilding. Expired or mismatched evidence cannot qualify publication.

### Database baseline qualification

For a [baseline change](../reference/stable-contracts.md#rolling-baseline), use
PostgreSQL 18 to compare fresh initialization from the candidate with the final
state produced by the retired migration interval. Check definitions, static
seed data, database permissions and runtime telemetry partition maintenance.
Run the PostgreSQL smoke check. For a stable roll, also verify that an isolated
database at the supported checkpoint skips the full initialization SQL and
applies only pending forward migrations.

### Release security checks

[`Release Dependency Audit`](../../.github/workflows/security.yml) runs only during qualification: `govulncheck` for both Go modules, `cargo audit` for the production Relay lockfile plus `cargo deny check advisories` for the Rust workspace, and `npm audit --omit=dev --audit-level=high` for production Web dependencies. Routine monitoring stays with GitHub-native Dependabot, CodeQL, and Secret scanning with Push Protection; see [Security](../../SECURITY.md) for reporting and supported versions.

Before image smoke and artifact upload, [image scanning](../../scripts/scan-release-images.sh) generates SPDX SBOMs with Syft and scans all nine `amd64` image archives with Grype against a freshly updated database: seven project images and pinned `postgres` and `otel`. Fixable High or Critical findings block qualification, including explicit PGDG PostgreSQL CPE matching in `postgres` and `backup` and Go module findings in `otel`. Unfixed findings remain visible in the logs. Native image smoke still runs on both architectures.

Agent package lifecycle checks reuse a locally available test image; otherwise they
pull it with at most three attempts, waiting two and four seconds between retries.
Container startup, package installation, and enrollment are not retried. A failed
download still fails qualification.
