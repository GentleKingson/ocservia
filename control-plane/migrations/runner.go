package migrations

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

const migrationLockID int64 = 764057383691829796

//go:embed sql/*.sql
var embeddedMigrations embed.FS

func migrationFS() (fs.FS, error) {
	return fs.Sub(embeddedMigrations, "sql")
}

func newProvider(pool *pgxpool.Pool) (*goose.Provider, func(), error) {
	fsys, err := migrationFS()
	if err != nil {
		return nil, nil, fmt.Errorf("load embedded migrations: %w", err)
	}
	db := stdlib.OpenDBFromPool(pool)
	cleanup := func() { _ = db.Close() }
	provider, err := goose.NewProvider(
		goose.DialectPostgres,
		db,
		fsys,
		goose.WithTableName("public.goose_db_version"),
		goose.WithAllowOutofOrder(false),
	)
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("initialize migration provider: %w", err)
	}
	return provider, cleanup, nil
}

func Open(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database configuration: %w", err)
	}
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		var version int
		if raw := conn.PgConn().ParameterStatus("server_version_num"); raw != "" {
			if parsed, parseErr := strconv.Atoi(raw); parseErr == nil && parsed > 0 {
				version = parsed
			}
		}
		if version == 0 {
			if err := conn.QueryRow(ctx, "SELECT current_setting('server_version_num')::integer").Scan(&version); err != nil {
				return fmt.Errorf("inspect PostgreSQL server version: %w", err)
			}
		}
		return validatePostgreSQLRelease(version, conn.PgConn().ParameterStatus("server_version"))
	}
	hasPoolMax, hasPoolMin := false, false
	if parsed, parseErr := url.Parse(databaseURL); parseErr == nil {
		q := parsed.Query()
		hasPoolMax = q.Has("pool_max_conns")
		hasPoolMin = q.Has("pool_min_conns")
	}
	if !hasPoolMax {
		cfg.MaxConns = 32
	}
	if !hasPoolMin {
		cfg.MinConns = 2
	}
	cfg.MaxConnLifetime = time.Hour
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.HealthCheckPeriod = 30 * time.Second
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect PostgreSQL: %w", err)
	}
	return pool, nil
}

// Migrate applies all embedded goose migrations sequentially under an exclusive
// PostgreSQL session advisory lock. Must be executed by the schema owner role.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	return withMigrationConnection(ctx, pool, func(conn *pgx.Conn) error {
		provider, cleanup, err := newProvider(pool)
		if err != nil {
			return err
		}
		defer cleanup()
		if err := admitSchemaVersion(ctx, conn, provider.ListSources(), true); err != nil {
			return err
		}
		if _, err := provider.Up(ctx); err != nil {
			return fmt.Errorf("apply PostgreSQL migrations: %w", err)
		}
		// Refresh the UTC partition window even when Goose has no pending migrations.
		if _, err := conn.Exec(ctx, `SELECT public.telemetry_ensure_month_partition(month AT TIME ZONE 'UTC')
			FROM generate_series(
				date_trunc('month', now() AT TIME ZONE 'UTC') - interval '1 month',
				date_trunc('month', now() AT TIME ZONE 'UTC') + interval '2 months',
				interval '1 month'
			) AS month`); err != nil {
			return fmt.Errorf("provision telemetry partitions: %w", err)
		}
		return nil
	})
}

// ValidateSchemaVersion verifies that the connected database is at the exact
// migration version embedded in this binary. Safe to run under the least-privilege
// runtime role (requires only SELECT on goose_db_version).
func ValidateSchemaVersion(ctx context.Context, pool *pgxpool.Pool) error {
	provider, cleanup, err := newProvider(pool)
	if err != nil {
		return err
	}
	defer cleanup()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire schema validation connection: %w", err)
	}
	defer conn.Release()
	return admitSchemaVersion(ctx, conn.Conn(), provider.ListSources(), false)
}

func admitSchemaVersion(ctx context.Context, conn *pgx.Conn, sources []*goose.Source, owner bool) error {
	var journalOID uint32
	if owner {
		// Do not ask the Provider for status: it can create its version table.
		var table bool
		if err := conn.QueryRow(ctx, `SELECT oid, relkind = 'r' FROM pg_catalog.pg_class
			WHERE oid = to_regclass('public.goose_db_version')`).Scan(&journalOID, &table); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("inspect Goose version table: %w", err)
		}
		if journalOID != 0 && !table {
			return errors.New("public.goose_db_version is not a PostgreSQL table")
		}
	}

	var current int64
	if !owner || journalOID != 0 {
		rows, err := conn.Query(ctx, `SELECT version_id, is_applied FROM public.goose_db_version ORDER BY id DESC`)
		if err != nil {
			return fmt.Errorf("read schema history from goose_db_version: %w", err)
		}
		versions := make(map[int64]bool)
		var version int64
		var applied bool
		if _, err := pgx.ForEachRow(rows, []any{&version, &applied}, func() error {
			if _, seen := versions[version]; !seen {
				versions[version] = applied
			} else if version == 0 {
				return errors.New("duplicate Goose initial version 0")
			}
			return nil
		}); err != nil {
			return fmt.Errorf("read schema history from goose_db_version: %w", err)
		}
		current, err = appliedSchemaVersion(sources, versions)
		if err != nil {
			return err
		}
	}

	if !owner {
		head := sources[len(sources)-1].Version
		if current != head {
			return fmt.Errorf("PostgreSQL schema version mismatch: database is at version %d, expected %d; run --migrate-only first", current, head)
		}
		return nil
	}
	if current != 0 {
		return nil
	}

	// A default database may contain Goose's table and its owned ID sequence
	// after an interrupted initialization. Other user schema objects block it.
	var empty bool
	if err := conn.QueryRow(ctx, `SELECT
		NOT EXISTS (SELECT 1 FROM pg_catalog.pg_namespace
			WHERE nspname NOT IN ('public', 'information_schema') AND nspname !~ '^pg_')
		AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend
			WHERE refclassid = 'pg_catalog.pg_namespace'::regclass AND refobjid = 'public'::regnamespace
			AND NOT (classid = 'pg_catalog.pg_class'::regclass AND objid IN ($1::oid,
				CASE WHEN $1::oid = 0 THEN 0::oid ELSE COALESCE(
					pg_get_serial_sequence('public.goose_db_version', 'id')::regclass::oid, 0::oid) END)))
		AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_extension WHERE extname <> 'plpgsql')
		AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_event_trigger)
		AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_publication)`, journalOID).Scan(&empty); err != nil {
		return fmt.Errorf("inspect PostgreSQL database before initialization: %w", err)
	}
	if !empty {
		return errors.New("nonempty PostgreSQL database has no applied Goose migrations; use a supported upgrade checkpoint or provision a fresh database for RC initialization")
	}
	return nil
}

// versions contains the newest Goose row by ID for each version. The pinned
// Provider considers any listed version applied when planning Up, so an effective
// rollback in the supported interval must be rejected before calling Up.
func appliedSchemaVersion(sources []*goose.Source, versions map[int64]bool) (int64, error) {
	if !versions[0] {
		return 0, errors.New("Goose history is missing the applied initial version 0")
	}
	baseline, head := sources[0].Version, sources[len(sources)-1].Version
	var current int64
	active := 0
	for version, applied := range versions {
		if version < 0 || (version >= baseline && !applied) {
			return 0, fmt.Errorf("invalid Goose migration state for version %d", version)
		}
		if applied {
			current = max(current, version)
			if version >= baseline {
				active++
			}
		}
	}
	if current == 0 && len(versions) == 1 {
		return 0, nil
	}
	if current < baseline {
		return 0, fmt.Errorf("PostgreSQL schema version %d is below baseline %d; use a supported upgrade checkpoint or provision a fresh database for RC initialization", current, baseline)
	}
	if current > head {
		return 0, fmt.Errorf("PostgreSQL schema version %d is newer than embedded head %d", current, head)
	}
	for _, source := range sources {
		if source.Version > current {
			break
		}
		if !versions[source.Version] {
			return 0, fmt.Errorf("Goose history is missing applied migration %d at schema version %d", source.Version, current)
		}
		active--
	}
	if active != 0 {
		return 0, fmt.Errorf("Goose history contains a migration outside the supported branch for versions %d through %d", baseline, head)
	}
	return current, nil
}

func withMigrationConnection(ctx context.Context, pool *pgxpool.Pool, run func(*pgx.Conn) error) (result error) {
	pooled, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire migration connection: %w", err)
	}
	// Reserve the lock session outside the pool so Goose can borrow even
	// when the caller configures pool_max_conns=1.
	conn := pooled.Hijack()
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()
	lockCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	_, err = conn.Exec(lockCtx, "SELECT pg_advisory_lock($1)", migrationLockID)
	cancel()
	if err != nil {
		return fmt.Errorf("lock migrations: %w", err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var unlocked bool
		err := conn.QueryRow(unlockCtx, "SELECT pg_advisory_unlock($1)", migrationLockID).Scan(&unlocked)
		if err != nil || !unlocked {
			if result == nil {
				if err != nil {
					result = fmt.Errorf("unlock migrations: %w", err)
				} else {
					result = errors.New("migration lock ownership was lost")
				}
			}
			return
		}
	}()
	return run(conn)
}

func GrantRuntimePrivileges(ctx context.Context, pool *pgxpool.Pool, role string) error {
	identifier := pgx.Identifier{role}.Sanitize()
	statements := []string{
		"GRANT USAGE ON SCHEMA public TO " + identifier,
		"GRANT SELECT ON public.goose_db_version TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON workspaces, nodes, operations TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON node_endpoint_keys, node_capabilities TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON node_bootstrap_tokens TO " + identifier,
		"GRANT SELECT, INSERT ON node_sealing_keys TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON node_trust_convergence TO " + identifier,
		"GRANT SELECT, INSERT ON audit_events TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON identities, auth_sessions, local_credentials TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON local_auth_attempts TO " + identifier,
		"GRANT SELECT, INSERT ON local_auth_bootstrap, audit_checkpoints TO " + identifier,
		"REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON break_glass_uses FROM " + identifier,
		"GRANT SELECT ON break_glass_uses TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON security_alerts TO " + identifier,
		"REVOKE ALL PRIVILEGES ON local_slice_jobs FROM " + identifier,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON commands, outbox_events, command_attempts, node_command_leases, operation_events TO " + identifier,
		"GRANT SELECT, INSERT ON agent_command_results TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON node_privd_attestation_keys TO " + identifier,
		"GRANT SELECT, INSERT ON transport_events TO " + identifier,
		"GRANT UPDATE (transport_cursor_valid) ON transport_events TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON transport_event_cursor TO " + identifier,
		"GRANT SELECT, INSERT ON transport_event_quarantine TO " + identifier,
		"GRANT USAGE ON SEQUENCE transport_events_ingest_sequence_seq TO " + identifier,
		"GRANT USAGE ON SEQUENCE operation_events_sequence_seq TO " + identifier,
		"GRANT SELECT, INSERT ON vpn_session_events, vpn_network_history TO " + identifier,
		"GRANT SELECT, INSERT ON telemetry_ingest_batches TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON node_observed_snapshots, node_sessions, vpn_session_history TO " + identifier,
		"GRANT DELETE ON node_sessions TO " + identifier,
		"GRANT SELECT, INSERT, DELETE ON node_ip_bans TO " + identifier,
		"GRANT UPDATE (seconds_remaining, observed_at) ON node_ip_bans TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON desired_users, desired_groups TO " + identifier,
		"GRANT SELECT, INSERT, DELETE ON observed_users, observed_groups TO " + identifier,
		"GRANT UPDATE (enabled, revision, observed_at) ON observed_users TO " + identifier,
		"GRANT UPDATE (members, revision, observed_at) ON observed_groups TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON desired_user_policies, user_policy_mutations, observed_user_usage, user_usage_cursors, user_policy_enforcements TO " + identifier,
		"GRANT DELETE ON user_policy_enforcements TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON connection_owner_fencing TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON node_config_state TO " + identifier,
		"GRANT SELECT, INSERT ON config_plans TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON config_apply_operations TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON certificates, artifact_operations, secret_provider_refs TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON agent_upgrade_operations TO " + identifier,
		"GRANT SELECT, INSERT ON node_agent_upgrade_results TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON agent_rollouts, agent_rollout_nodes TO " + identifier,
		"GRANT SELECT, INSERT ON telemetry_security_events, telemetry_samples TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE ON telemetry_rollups_5m, telemetry_rollups_1h TO " + identifier,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON telemetry_rollup_queue TO " + identifier,
		"GRANT EXECUTE ON FUNCTION telemetry_ensure_upcoming_partitions() TO " + identifier,
		"REVOKE ALL ON FUNCTION telemetry_ensure_month_partition(timestamptz) FROM " + identifier,
		"REVOKE DELETE, TRUNCATE ON telemetry_rollups_5m, telemetry_rollups_1h FROM " + identifier,
		"GRANT EXECUTE ON FUNCTION telemetry_prune_rollups(timestamptz) TO " + identifier,
		// A column write privilege permits locking reads; the trigger still rejects runtime writes.
		"GRANT UPDATE(event_hash) ON audit_events TO " + identifier,
		"GRANT EXECUTE ON FUNCTION audit_compact_detail(uuid,bytea,text,bytea,timestamptz) TO " + identifier,
		"GRANT EXECUTE ON FUNCTION prune_vpn_history() TO " + identifier,
		"GRANT EXECUTE ON FUNCTION security_compact_details(timestamptz) TO " + identifier,
	}
	for _, statement := range statements {
		if _, err := pool.Exec(ctx, statement); err != nil {
			return fmt.Errorf("grant privileges to runtime role %q: %w", role, err)
		}
	}
	var unsafe bool
	if err := pool.QueryRow(ctx, `SELECT has_table_privilege($1,'break_glass_uses','INSERT,UPDATE,DELETE,TRUNCATE')`, role).Scan(&unsafe); err != nil {
		return err
	}
	if unsafe {
		return errors.New("runtime inherits write access to historical emergency access evidence; remove the inherited grant")
	}
	if err := pool.QueryRow(ctx, `SELECT has_table_privilege($1,'telemetry_rollups_5m','DELETE,TRUNCATE') OR has_table_privilege($1,'telemetry_rollups_1h','DELETE,TRUNCATE')`, role).Scan(&unsafe); err != nil {
		return err
	}
	if unsafe {
		return errors.New("runtime inherits unrestricted telemetry cleanup privileges; remove the inherited grant")
	}
	if err := pool.QueryRow(ctx, `SELECT has_schema_privilege($1,'public','CREATE')
		OR has_function_privilege($1,'telemetry_ensure_month_partition(timestamptz)','EXECUTE')
		OR NOT has_function_privilege($1,'telemetry_ensure_upcoming_partitions()','EXECUTE')`, role).Scan(&unsafe); err != nil {
		return err
	}
	if unsafe {
		return errors.New("runtime telemetry partition maintenance privileges are missing or unrestricted")
	}
	return nil
}

func validatePostgreSQLVersion(version int) error {
	if version/10000 != 18 {
		return fmt.Errorf("PostgreSQL requires server major version 18, got %d", version/10000)
	}
	return nil
}

func validatePostgreSQLRelease(version int, release string) error {
	if err := validatePostgreSQLVersion(version); err != nil {
		return err
	}
	if strings.Contains(release, "beta") || strings.Contains(release, "rc") || strings.Contains(release, "devel") {
		return errors.New("PostgreSQL requires a stable 18.x release")
	}
	return nil
}
