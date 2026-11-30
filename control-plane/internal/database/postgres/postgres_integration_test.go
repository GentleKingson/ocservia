//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/GentleKingson/ocservia/control-plane/internal/testutil"

	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
	"github.com/GentleKingson/ocservia/control-plane/internal/telemetry"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func testBackend(t *testing.T) *postgres.Backend {
	t.Helper()
	dsn := os.Getenv("OCSERV_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("OCSERV_TEST_DATABASE_URL is not set")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	testutil.NoError(t, err)
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	testutil.NoError(t, err)
	t.Cleanup(pool.Close)
	return postgres.WrapPool(pool)
}

func TestTransactionCancellationRollbackIntegration(t *testing.T) {
	b := testBackend(t)
	ctx := context.Background()
	for isolation, want := range map[database.Isolation]string{database.DefaultIsolation: "", database.ReadCommitted: "read committed", database.RepeatableRead: "repeatable read", database.Serializable: "serializable"} {
		err := postgres.Within(ctx, b, isolation, func(tx *postgres.Tx) error {
			var level string
			if err := tx.QueryRow(ctx, "SHOW transaction_isolation").Scan(&level); err != nil {
				return err
			}
			if want != "" && level != want {
				t.Fatalf("isolation %q != %q", level, want)
			}
			return nil
		})
		testutil.NoError(t, err)
	}
	err := postgres.Within(ctx, b, database.ReadCommitted, func(tx *postgres.Tx) error {
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		_, err := tx.Exec(cancelled, "SELECT 1")
		return err
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	deadline, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	err = postgres.Within(deadline, b, database.ReadCommitted, func(tx *postgres.Tx) error {
		_, err := tx.Exec(deadline, "SELECT pg_sleep(5)")
		return err
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: %v", err)
	}
	if err := b.Pool().Ping(ctx); err != nil {
		t.Fatalf("pool after cleanup: %v", err)
	}
	tx, err := postgres.Begin(ctx, b, database.ReadCommitted)
	testutil.NoError(t, err)
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(tx.Commit(ctx), database.ErrTxClosed) {
		t.Fatal("commit after rollback")
	}
}

func TestUsageCrossStoreTransactionIntegration(t *testing.T) {
	b := testBackend(t)
	ctx := context.Background()
	// One pooled connection keeps temporary fixtures isolated from real data.
	for _, sql := range []string{
		`CREATE TEMP TABLE node_sessions (node_id uuid, session_id text, connected_at timestamptz, start_estimated boolean, bytes_in bigint, bytes_out bigint, vpn_ip inet, PRIMARY KEY(node_id,session_id))`,
		`CREATE TEMP TABLE user_usage_cursors (node_id uuid, session_id text, connected_at timestamptz, username text, rx_bytes bigint, tx_bytes bigint, observed_at timestamptz, generation text, boot_id text, agent_instance_id uuid, PRIMARY KEY(node_id,session_id,connected_at))`,
		`CREATE TEMP TABLE observed_user_usage (node_id uuid, username text, period text, period_start timestamptz, rx_bytes bigint, tx_bytes bigint, observed_at timestamptz, rx_observed_at timestamptz, tx_observed_at timestamptz, PRIMARY KEY(node_id,username,period,period_start))`,
	} {
		_, err := b.Exec(ctx, sql)
		testutil.NoError(t, err)
	}
	for _, rollback := range []bool{true, false} {
		sentinel := errors.New("business failure")
		err := postgres.Within(ctx, b, database.ReadCommitted, func(tx *postgres.Tx) error {
			checkSessionQuota(t, tx)
			if rollback {
				return sentinel
			}
			return nil
		})
		if rollback && !errors.Is(err, sentinel) || !rollback && err != nil {
			t.Fatal(err)
		}
		var cursors, totals int
		if err := b.QueryRow(ctx, "SELECT (SELECT count(*) FROM user_usage_cursors),(SELECT count(*) FROM observed_user_usage)").Scan(&cursors, &totals); err != nil {
			t.Fatal(err)
		}
		if rollback && (cursors != 0 || totals != 0) || !rollback && (cursors == 0 || totals != 4) {
			t.Fatalf("atomicity: cursors=%d totals=%d", cursors, totals)
		}
	}
}

func checkSessionQuota(t *testing.T, tx *postgres.Tx) {
	t.Helper()
	ctx, node := context.Background(), uuid.New()
	start := time.Date(2026, 1, 5, 0, 0, 1, 0, time.UTC)
	snap := telemetry.Snapshot{AgentInstance: uuid.New(), ObservedAt: start}
	s := telemetry.Session{ID: "17", Username: "alice", StartEstimated: true, BytesOutMissing: true, ConnectedAt: start}
	observe := func(rx, want int64) {
		t.Helper()
		s.BytesIn = rx
		snap.ObservedAt = snap.ObservedAt.Add(time.Second)
		testutil.NoError(t, telemetry.RecordUsageTx(ctx, tx, node, snap, []telemetry.Session{s, s}))
		_, err := tx.Exec(ctx, `INSERT INTO node_sessions(node_id,session_id,connected_at,start_estimated,bytes_in) VALUES($1,$2,$3,$4,$5)
		 ON CONFLICT(node_id,session_id) DO UPDATE SET connected_at=EXCLUDED.connected_at,start_estimated=EXCLUDED.start_estimated,bytes_in=EXCLUDED.bytes_in`, node, s.ID, s.ConnectedAt, s.StartEstimated, rx)
		testutil.NoError(t, err)
		var got int64
		var rxAt, txAt *time.Time
		testutil.NoError(t, tx.QueryRow(ctx, `SELECT rx_bytes,rx_observed_at,tx_observed_at FROM observed_user_usage WHERE node_id=$1 AND username=$2 AND period='monthly'`, node, s.Username).Scan(&got, &rxAt, &txAt))
		if got != want || rxAt == nil || txAt != nil {
			t.Fatalf("%s sample %d: usage %d, want %d; directions %v/%v", s.Username, rx, got, want, rxAt, txAt)
		}
	}
	observe(100, 0) // Estimated start: baseline only.
	observe(105, 5)
	snap.AgentInstance, s.ConnectedAt = uuid.New(), snap.ObservedAt.Add(time.Second)
	s.BytesInMissing = true
	observe(0, 5) // No measurement after restart; retain the previous baseline.
	observe(0, 5)
	s.BytesInMissing = false
	observe(120, 20)
	observe(0, 20) // A measured reset to zero is not a missing reading.
	observe(7, 27)
	s.StartEstimated = false
	s.ConnectedAt, s.Generation = start.Truncate(time.Minute), "one"
	observe(9, 29) // Refining the start doesn't start a new epoch.
	s.BytesInMissing = true
	observe(0, 29)
	s.BytesInMissing = false
	observe(12, 32)
	observe(3, 35) // A measured nonzero decrease is also a reset.
	s.Generation = "two"
	observe(20, 55) // Same numeric ID, user and timestamp, different generation.
	s.Username = "bob"
	observe(30, 30)
	_, err := tx.Exec(ctx, `DELETE FROM node_sessions WHERE node_id=$1`, node)
	testutil.NoError(t, err)
	observe(40, 70) // Prior absence fences even an identical key.
}

func TestServerErrorClassificationIntegration(t *testing.T) {
	b := testBackend(t)
	ctx := context.Background()
	for code, want := range map[string]error{"23505": database.ErrUnique, "23503": database.ErrForeignKey, "40001": database.ErrSerialization, "40P01": database.ErrDeadlock, "42501": database.ErrPermission} {
		_, err := b.Exec(ctx, "DO $$ BEGIN RAISE EXCEPTION USING ERRCODE='"+code+"'; END $$")
		if !errors.Is(err, want) {
			t.Fatalf("want %v: %v", want, err)
		}
	}
	var v int
	if err := b.QueryRow(ctx, "SELECT 1 WHERE false").Scan(&v); !errors.Is(err, database.ErrNotFound) {
		t.Fatal(err)
	}
}
