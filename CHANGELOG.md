# Changelog

This file is a concise history of user-visible changes in stable ocservia
releases. Release dates, detailed notes, pull requests, assets, and validation
information are published on
[GitHub Releases](https://github.com/GentleKingson/ocservia/releases).

Future entries keep only durable user-facing changes. Internal refactors,
CI-only changes, and detailed release evidence belong in pull requests,
workflows, or GitHub Release notes rather than being duplicated here.
Use only relevant sections, such as Highlights, Breaking changes, Security,
Changed, Fixed, or Upgrade notes, and link to the full release notes.
Omit empty sections; a patch release may contain only Fixed.
Previously published entries remain unchanged.

The format is inspired by [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
ocservia uses
[Semantic Versioning](https://semver.org/), except for the explicitly breaking
compatibility-policy reset in v1.1.0 described below.

## Unreleased

### Highlights

- Add searchable VPN session history and optional per-node Linux conntrack
  auditing. The Audit page filters by node, user, time and destination IP
  for network records, and exports loaded results as JSON. Existing externally
  managed ocserv configurations need to invoke the packaged session hook.
  [Node setup](docs/operations/agent-lifecycle.md#vpn-audit-collection)
- Rebuild the Vue 3 console with shadcn-vue and Tailwind CSS v4, including
  filtered node tables, configuration dialogs, approvals and rollout views.
- Add Quick installation for a new Integrated host with bundled PostgreSQL,
  ACME TLS, generated protected material and separate initial Local admin
  and approver accounts. Manual installation remains available.
- Add Integrated ACME for distinct Controller and Relay DNS names.
- Install the Controller and managed nodes from version-stamped GitHub Release
  assets without Git or a source checkout, with an interactive TTY wizard by
  default and `--non-interactive --config` for automation.

### Breaking changes and upgrade notes

- Deploy matched Controller and native Agent packages. Runtime sessions require
  both enrolled password sealing descriptors, and live session telemetry must
  report its start source. The owner migration removes the inferred start flag
  without rewriting historical observations or usage totals.
- Remove MySQL 8.4 LTS support across the Controller, SQL schema and migration
  artifacts, installation and Compose descriptors, `mysql_backup` image and
  backup/restore scripts, and CI gates. PostgreSQL 18.x (`bundled` or
  `external`) is now the sole supported relational database. Existing MySQL
  configurations and saved `deployment-profile.json` states fail closed before
  host, container, or volume changes without silent backend switching or data
  deletion, and unverified cross-engine automatic migration is unsupported.
- Move PostgreSQL database artifacts to epoch 2, revision 5. The sole previous
  checkpoint is `v1.2.0@169102557cd610847c9f6ac2083336cdcf82c483`, epoch 1 /
  revision 0. Earlier PostgreSQL databases must reach that checkpoint first;
  the new binary cannot replay the removed migration history. Retain a verified
  backup and the existing audit keys before upgrading. There is no reverse SQL
  migration or general historical binary rollback guarantee. See the
  [database migration contract](docs/reference/stable-contracts.md#database).
- Require `OCSERV_CONTROLLER_ENDPOINT_ID` for normal production Controller
  startup; database-only one-shot commands remain exempt.
- Rename the OpenTelemetry instrumentation scope `ocservia.localslice` to
  `ocservia.transportevents` and its `local_slice.*` spans to
  `transport.event.ingest`, `development.simulation.queue` and
  `development.simulation.dispatch`. Update collector filters, queries and
  alerts when deploying.

### Security

- Update bundled SQLite and rustix for RUSTSEC-2026-0459 and
  RUSTSEC-2026-0486.
- Update rustls to 0.23.46 in the Rust workspace and independent Relay build
  for RUSTSEC-2026-0346, RUSTSEC-2026-0347, RUSTSEC-2026-0348 and
  RUSTSEC-2026-0349.
- Enforce Content Security Policy in Standalone and Integrated gateways,
  including gateway error responses.
- Update Go to 1.26.11, Controller `x/net` to v0.60.0 and affected Vue,
  source-map and Vite dependencies for published advisories. Go vulnerability
  scanning now covers both Controller and Signer modules.
- Update the PostgreSQL backup image's libsasl2 packages and pin the Web
  build's `minimatch` to 11.0.3 for published advisories.

### Fixed

- The node list now reports rolling-upgrade eligibility, so eligible nodes can
  be selected for an Agent rollout in the console.
- Fence asynchronous rollout state across Workspace changes and retain an
  unconfirmed rollout start after a rejected retry.
- Recover console refresh after sleep and offer a reload when a page chunk
  cannot load, preserving unsaved input until the operator chooses to reload.

## [1.2.0](https://github.com/GentleKingson/ocservia/releases/tag/v1.2.0)

### Database support and initialization

- Support PostgreSQL 18.x and MySQL 8.4 LTS only; retire PostgreSQL 17 and
  MariaDB active deployment, CI and backup paths.
- Initialize new databases from current backend schema snapshots with explicit
  provenance. Existing databases retain their history and advance only through
  forward migrations or revisions.
- PostgreSQL 17 requires an operator-managed major upgrade before this
  Controller can connect. PostgreSQL 18 uses the parent volume mount at
  `/var/lib/postgresql`; legacy layouts are refused before initialization.
  Changing a MariaDB backend setting does not convert its database to MySQL.

## [1.1.0]

### Breaking Policy Change

- v1.1.0 removes software-version compatibility admission and the previous
  cross-version support promise. Despite the chosen minor version number, this
  is not a fully backward-compatible SemVer minor release. Acceptance covers
  the current candidate, not arbitrary upgrades, downgrades, or shared databases.
- An explicitly selected, valid, authorized target is no longer rejected merely
  because its version is lower, equal, higher, or not comparable to an observed
  source version. This does not make that operation safe or guarantee success.
  Previously installed scripts and published releases are not changed retroactively.

### Removed

- Controller upgrade/rollback version-order, schema-range, and deployment-descriptor
  compatibility gates; Agent version-order admission across API preflight,
  operation creation, rollout eligibility, scheduling, and the Rust executor.
- The public `--schema-compatibility-check` CLI, its configuration/startup mode,
  and the readiness response's `schema_version` field. Readiness checks actual
  current service and database availability instead of historical compatibility.
- PostgreSQL, MySQL, and MariaDB historical version-range and unknown-completed-
  migration admission gates, unused PostgreSQL down SQL, and dedicated historical
  upgrade/downgrade/mixed-version matrices, workflows, scripts, and fixtures.
- Automatic legacy Controller application-network conversion, legacy Agent key
  reenrollment and PKCS#12 conversion, and missing-launcher inference of an old
  package's single-Relay incompatibility. Unsupported layouts require deliberate
  redeployment planning; they are not silently converted or destroyed.

### Retained

- Exact target source checkout for Controller lifecycle operations, artifact-based
  retry identity, atomic state commits, and real execution failures. A reused
  version string does not make different artifacts identical.
- Target version syntax/display; runtime trusted keys, authorized upgrade
  digests, source checkout and architecture validation; actual referenced launchers
  and safe package extraction. No new force/skip compatibility switches exist.
- Real command capability checks, RBAC and approvals, command binding, idempotency,
  replay protection, generation/lease fencing, and Signer identity and revision.
- Current database initialization, execution receipts, known migration content
  integrity, locks/transactions, partial-failure handling, and owner/runtime
  privilege separation. Unknown unfinished work and real SQL errors still fail.
- Current standalone and integrated deployment boundaries, native Linux amd64 and
  arm64 products, supported OS/runtime requirements, PostgreSQL 17/18, MySQL 8.4,
  and MariaDB 12.3 validation. No automatic deployment-mode or database-backend
  conversion is introduced. See the [current support policy](https://github.com/GentleKingson/ocservia/blob/v1.1.0/docs/reference/support-policy.md).

### Operational Risk

- Cross-version replacement can fail or leave an older executable unable to read
  persistent data. Plan backups, recovery, and any required redeployment before
  changing versions; an absent compatibility rejection is not a safety verdict.
- No automatic reverse database migration, persistent-state overwrite, identity
  reset, or production deployment is performed by this policy change. Current
  correctness, security, integration, and resilience checks remain release gates.

## [1.0.1]

Designated as the first recommended stable production baseline once published.
`v1.0.0` remains a supported in-place upgrade source; pre-1.0 installations
must be redeployed to enter `1.x`. See the
[1.0 support and versioning policy](https://github.com/GentleKingson/ocservia/blob/v1.0.1/docs/reference/support-policy.md).

### Added

- Controller image security gate with per-image, per-architecture SPDX SBOMs
  and vulnerability reports bound to the exact release images. Fixable High
  and Critical OS-package findings block publication unless covered by an
  explicit, unexpired exemption.
- Registered `v1.0.0` native upgrade baseline and application compatibility
  checks for published `v1.0.0` nodes against the candidate Controller on
  `amd64` and `arm64`.

### Changed

- Unified release acceptance builds candidate products once and reuses them
  for upgrade, compatibility, business, and image-security checks before
  publication. Integration and resilience checks are selected from the
  complete change set since the last published stable release.
- Native upgrade validation runs in separate jobs, so other product consumers
  no longer wait for upgrade results. Test images are prepared once per
  architecture and shared through verified same-run artifacts; each consumer
  retains isolated runtime state.
- Native Agent builds reuse architecture-specific Rust compilation caches,
  and Controller transport builds cache dependency layers. Every candidate
  still runs the locked build and required validation before publication.

### Fixed

- Controller bootstrap clones public source files with container-readable
  permissions, so PostgreSQL initialization and OTel configuration work for
  non-root container users. Source roots, secrets, and lifecycle state keep
  their protected permissions.
- G6 database connection-growth measurement uses a bounded warm-up baseline;
  resource-sampler failures retain diagnostic details.
- Bundled PostgreSQL backup health checks probe during the startup grace
  period on Docker Engine 25+, avoiding a wait for the normal five-minute
  interval when the first backup is ready.
- Parallel ocserv adapter tests no longer retain writable executable-fixture
  descriptors or provisioning locks across child processes.

## [1.0.0]

This section identifies the release line, not its publication status. The
actual GitHub Release determines publication and the release date.

### Added

- Complete-configuration planning for matched nodes: complete-file ConfigPlan
  with the node-local TLS profile, explicit capability negotiation, logical,
  materialized, and command hashes, transactionally bound approval, exact
  rollback, and durable recovery. Root rejects changed non-reloadable
  startup bindings before effects; initial activation and TLS path migration
  require separately authorized maintenance.
- Browser-based approval review and decision for configuration and
  certificate workflows, including fresh-certificate approvals and immutable
  generated summary maps.
- Published 1.0 stable-contract inventory and finite compatibility matrix:
  frozen HTTP, CLI/configuration, installation, package-name, protocol,
  signing, and durable-state contract surfaces with reviewed rolling-window
  exclusions.
- Verified native upgrade baseline for `v0.6.2`, registered with checksum
  manifests and independently anchored key pins.
- Formal G6 production-readiness acceptance evidence: two-failure-domain HA
  with PostgreSQL primary failure, old-primary write fencing, PITR restore,
  scheduler and connection-owner takeover with stale-term rejection, the three
  outbox crash-window recoveries, dual-relay authenticated failover,
  direct↔relay transitions, reconnect-storm recovery, and a continuously
  sampled fault-free window with fifty real Agents under the frozen SLO
  contract.
- 1.0 support and versioning policy: SemVer scope, deprecation windows,
  Controller/node version windows, platform support index, deployment
  capability distinctions, and security review posture.

### Changed

- Transport security baseline: vendored `iroh`/`iroh-relay` pinned to `1.2.0`
  with a hardened relay configuration baseline.
- Controller HTTP modules, Web feature ownership, and API transport were
  reorganized internally; the public `/api/v1` contract and the locked HTTP
  behavior baseline are unchanged.

### Fixed

- ocserv adapter cancellation hardening, with real ocserv `1.5.0`
  compatibility validation (concurrent mutations, replay, live-session
  termination, and invalid-configuration rejection coverage).
- ConfigPlan now binds the current configuration revision instead of a stale
  one, and restored operations bind to the selected certificate.
- Node-detail asynchronous workflows are isolated from unrelated Web state.
- Strict-wire contract coverage completed for all production command payloads;
  unknown fields, wrong wire types, and truncated nested messages are rejected
  before journal or effect.

## [0.6.2] - 2026-09-19

Bundled PostgreSQL initialization no longer passes application or backup
passwords through process arguments. See the
[v0.6.2 release notes](https://github.com/GentleKingson/ocservia/releases/tag/v0.6.2).

## [0.6.1] - 2026-09-16

Dedicated relay deployment: a single authenticated relay is supported (without
redundancy), a dedicated relay-egress network separates external relay
connectivity, and package lifecycle handles the versioned Agent relay launcher
and systemd drop-in. See the
[v0.6.1 release notes](https://github.com/GentleKingson/ocservia/releases/tag/v0.6.1).

## [0.6.0] - 2026-09-15

Unified local/OIDC authentication, PostgreSQL database boundaries with external
MySQL/MariaDB support and backup/restore workflows, shared native Agent payload
builds at the Rocky Linux 9 / glibc 2.34 ABI floor with real DEB/RPM lifecycle
checks, and manual native upgrade validation against pinned `v0.5.2` assets.
See the
[v0.6.0 release notes](https://github.com/GentleKingson/ocservia/releases/tag/v0.6.0).
