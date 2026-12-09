# Validation and release

Pick the smallest validation target that covers what you changed. Direct `go`, `cargo`, or `npm` commands require `source scripts/env.sh` from the repository root first, and Go checks require a private `0700` `TMPDIR` (handled automatically by `scripts/go-check.sh`).

## Development and delivery

- **Default: Commit / Push `main`**. Complete the smallest local checks covering a routine change, commit directly to `main`, then push directly to `main` with explicit user authorization. The existing Basic CI automatically checks the pushed change set; creating a PR, waiting for PR CI, and merging a PR are not required delivery steps.
- **Optional PR review**. Large refactors, security-sensitive changes, and multi-contributor work may use a PR for review. Creating or merging a PR still requires explicit authorization.
- **CI failure recovery**. Restore `main` with a fix commit or `git revert`; subsequent pushes remain subject to the existing user-authorization boundary. Force push is prohibited.
- **Release boundary**. Direct pushes do not authorize tagging, publication, or deployment. Formal releases retain the same-SHA qualification and human confirmation described in [Release policy](#release-policy).

### Dependency maintenance

[Dependabot configuration](../../.github/dependabot.yml) defines five monthly
entries: Controller Go, Signer Go, Rust, npm, and GitHub Actions. Each groups
ordinary Patch updates as `patch-updates` with one open version-update PR.
Minor and Major upgrades require manual review.

GitHub-native Security Updates use separate scheduling and limits and may cross
Minor or Major versions. Do not block fixes with blanket ignores or version
ceilings, or relax constraints automatically after resolution failures. Preserve
the existing exact-version requirements, lockfiles, Actions pins, integrity
checks, and Release Dependency Audit.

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
(
  source scripts/go-test-environment.sh
  export TMPDIR="$(private_go_tmpdir command-wire)"
  trap 'rm -rf -- "$TMPDIR"' EXIT
  (cd control-plane && timeout 60s go test -count=1 ./internal/commandauth ./internal/semanticpayload ./internal/privdattestation)
)
(cd rust && timeout 60s cargo test --locked --lib -p ocservia-contracts -p ocservia-command-authorization -p ocservia-privd-attestation)
```

When intentionally updating wire fixtures, run the Go test with `UPDATE_STRICT_WIRE_FIXTURES=1`, rerun both suites without it, and inspect the diff.

### Build an Agent package

Build release binaries on the target architecture, then package them with nFPM:

```bash
source scripts/env.sh
export VERSION=2.0.0 PACKAGE_ARCH=amd64 SOURCE_DATE_EPOCH=1786147200
export OUTPUT_DIR="$PWD/dist"
(cd rust && OCSERV_AGENT_RELEASE_VERSION="$VERSION" cargo build --locked --release \
  -p ocservia-agent -p ocservia-privd -p ocservia-upgrader)
bash scripts/package-native-agent.sh
```

This produces local packages; it does not qualify a release. Installation and
recovery are in [Agent lifecycle](../operations/agent-lifecycle.md).

### Basic CI

[Basic CI](../../.github/workflows/ci.yml) runs for every push to `main` and
every pull request. Automatic Quick runs select the union of product checks
from [ci-relevance.sh](../../scripts/ci-relevance.sh); that router owns the path
rules. Source style, documentation, policy and hygiene checks always run.

Root documentation on the router's whitelist and Markdown under `docs/`
normally select only Engineering. Markdown elsewhere follows its owning path:
`control-plane/internal/auth/password_blocklist/README.md` selects Controller
Go and PostgreSQL smoke. Shared contracts select their language checks plus
database smoke. Deletions, renames, unknown paths, empty or failed diffs, and
invalid or non-ancestor baselines conservatively select every group.

`Product Checks Result` requires selected jobs to succeed and unselected Quick
jobs to be skipped; `Basic CI Result` requires that workflow to succeed. Main
pushes retain independent SHA-specific runs; newer PR commits cancel superseded
PR runs. A missing contract baseline fails comparison.

Manual Quick and Full both select every group. Quick uses Web `basic`; Full
adds Go's race detector and Web `full`, including desktop Playwright against
built assets with mocked APIs. It does not start the Controller. Compose-based
`make e2e` is separate acceptance. Contract comparison uses the PR merge base,
the push's previous SHA, or manual `contract_base_ref`; see
[schema sources and compatibility](../reference/stable-contracts.md#schema-sources-and-generation).

[Controller Build Cache](../../.github/workflows/controller-cache.yml) warms
only `control`, `transport`, `relay`, and `signer`, natively on `amd64` and
`arm64`. Trusted `main` pushes trigger it for dependency, compiler, Dockerfile
and shared build inputs in the workflow's `paths` list. Ordinary source,
tests, Markdown and installation changes do not trigger prewarming.

Cache refresh is independent of `Basic CI Result` and release qualification.
Only trusted main-push provisioning writes shared Controller BuildKit caches;
release builds restore them with bounded no-cache fallback and still build all
seven project images with runtime OS security updates. Basic Go/Rust cache
saves remain restricted to successful `main` pushes.

## Release policy

- **Qualification ([`release-check.yml`](../../.github/workflows/release-check.yml))**: Run manually on `main` for `X.Y.Z` or `X.Y.Z-rc.N`. Supply the prior tag or approved commit as `contract_base_ref`: it must resolve to a different ancestor containing the Protobuf configuration and OpenAPI schema. Release Check requires Full Product Checks on the candidate SHA, dependency audit, native `amd64`/`arm64` Agent packages and Controller images, image smoke, package and asset verification. Successful evidence in `release-check.json` binds the candidate SHA, contract baseline SHA, version, run attempt, original artifact IDs, and product manifest or archive digests.
- **Publication ([`release.yml`](../../.github/workflows/release.yml))**: After Release Check passes for the exact candidate and version, a human confirms and pushes the signed/approved `v*.*.*` tag for that SHA. The publication workflow revalidates eligibility and publishes only the original qualified artifacts, without rebuilding. Expired or mismatched evidence cannot qualify publication.

Release Check does not exercise a live production deployment, real VPN traffic,
production backup/restore, or a cross-version node upgrade matrix. Those need
separate evidence for the exact release and environment. Parser fixtures and
target-version regression checks do not expand
[production support](../operations/production-deployment.md#support-scope).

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
