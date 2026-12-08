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
| Fast workspace tests | `make test` | Runs unit tests across Go (`control-plane`, `signer`), Rust (`--lib --bins`), and Web (`npm test`). `make test-go`, `make test-rust`, and `make test-web` select one stack through `scripts/test.sh [go\|rust\|web]`; Go always gets a private temporary directory. |
| Go (`control-plane`, `signer`) | `scripts/go-check.sh standard` | Runs `gofmt`, `go vet`, and `go test -count=1`; use `full` for `-race`. |
| Rust | `make rust-check` | Runs `cargo fmt --check`, `cargo clippy -- -D warnings`, and `cargo test --workspace --all-features --lib --bins`. |
| Web | `scripts/web-check.sh basic` | Runs Prettier, ESLint, `vue-tsc`, Vitest, and Vite build; `full` adds desktop Playwright E2E. |
| PostgreSQL 18 smoke | `scripts/database-postgres-smoke.sh` | Starts one disposable PostgreSQL container using the Controller release's pinned image and runs `go test -tags=integration` core smoke checks. |
| Docs, scripts & hygiene | `make docs-check`, `scripts/lint.sh source-style`, `scripts/test-hygiene-check.sh` | Checks Markdown links, ShellCheck/Ruff, fixed sleeps in Go and Rust unit tests, and Go PostgreSQL integration tags. Test and production line counts and their ratio are informational only. |
| Full local baseline | `make verify` | Runs lint, breaking checks, Go, Rust, Web, boundary checks, generated cleanliness, and test hygiene. |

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

[`.github/workflows/ci.yml`](../../.github/workflows/ci.yml) runs on every push to `main` and on optional pull requests, reporting `Basic CI Result` for the checked candidate SHA. The routing job runs documentation, public-repository policy, test hygiene, and source/systemd Agent boundary checks once. `scripts/ci-relevance.sh` selects the remaining jobs (`ci-tools`, `go`, `rust`, `web`, `database-smoke`) from the changed inputs. For example, Protobuf changes select contract, Go, and Rust checks; OpenAPI changes select contract, Go, and Web checks because the Controller checks route conformance against the spec. Shared tooling and unknown paths select all suites. Automatic runs use `quick` (`go-check.sh standard`); manual `workflow_dispatch` runs all suites with either `quick` or `full` (`go-check.sh full`).

Controller build-cache refresh selects affected image inputs on pushes to `main`. Shared validation-entrypoint changes, unknown paths and unavailable diffs select all suites and Controller caches. The cache refresh is not part of `Basic CI Result` and does not replace the release builds or smoke checks. `scripts/controller_release_manifest.py` owns the seven project image roles and pinned PostgreSQL/OTel references used by publication, product identity and `scripts/release-common.sh`.

## Release policy

- **Qualification (`release-check.yml`)**: Runs on `main` for a target version (`X.Y.Z` or `X.Y.Z-rc.N`). It verifies same-commit `Basic CI Result`, requires [`Release Dependency Audit`](../../.github/workflows/security.yml) to pass for Go, Rust (including the independent production Relay lockfile), and production Web dependency advisories, builds native `amd64`/`arm64` Agent packages and Controller images (with `amd64` OS vulnerability scanning via `scripts/scan-release-images.sh`, dual-arch native image smoke via `scripts/release-controller-image-smoke.sh`, and asset verification via `scripts/validate-release-packages.sh`), and writes the `release-check.json` receipt. The dependency audit is callable only by a workflow, runs only for release qualification, and is not part of Basic CI; routine monitoring belongs to GitHub-native Security and quality (Dependabot, CodeQL, and Secret scanning).
- **Publication (`release.yml`)**: After `Release Check` passes for the exact candidate SHA and a human confirms tagging, signed/approved `v*.*.*` tag pushes for that SHA trigger publication of immutable GitHub Release assets and container images.

Agent package lifecycle checks reuse a locally available test image; otherwise they
pull it with at most three attempts, waiting two and four seconds between retries.
Container startup, package installation, and enrollment are not retried. A failed
download still fails qualification.
