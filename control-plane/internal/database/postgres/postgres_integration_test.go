//go:build integration

package postgres

import (
	"context"
	"errors"
	"github.com/GentleKingson/ocservia/control-plane/internal/testutil"
	"os"
	"testing"
	"time"

	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	userstore "github.com/GentleKingson/ocservia/control-plane/internal/useroperations/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func testBackend(t *testing.T) *Backend {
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
	return WrapPool(pool)
}

func TestTransactionCancellationRollbackIntegration(t *testing.T) {
	b := testBackend(t)
	ctx := context.Background()
	for isolation, want := range map[database.Isolation]string{database.DefaultIsolation: "", database.ReadCommitted: "read committed", database.RepeatableRead: "repeatable read", database.Serializable: "serializable"} {
		err := database.Within(ctx, b, isolation, func(tx database.Tx) error {
			var level string
			if err := tx.(*transaction).QueryRow(ctx, "SHOW transaction_isolation").Scan(&level); err != nil {
				return err
			}
			if want != "" && level != want {
				t.Fatalf("isolation %q != %q", level, want)
			}
			return nil
		})
		testutil.NoError(t, err)
	}
	err := database.Within(ctx, b, database.ReadCommitted, func(tx database.Tx) error {
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		_, err := tx.(*transaction).Exec(cancelled, "SELECT 1")
		return err
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	deadline, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	err = database.Within(deadline, b, database.ReadCommitted, func(tx database.Tx) error {
		_, err := tx.(*transaction).Exec(deadline, "SELECT pg_sleep(5)")
		return err
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: %v", err)
	}
	if err := b.pool.Ping(ctx); err != nil {
		t.Fatalf("pool after cleanup: %v", err)
	}
	tx, err := b.Begin(ctx, database.ReadCommitted)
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
		err := database.Within(ctx, b, database.ReadCommitted, func(tx database.Tx) error {
			checkSessionQuota(t, tx.(*transaction))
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

func checkSessionQuota(t *testing.T, tx *transaction) {
	t.Helper()
	ctx, node := context.Background(), uuid.New()
	start := time.Date(2026, 1, 5, 0, 0, 1, 0, time.UTC)
	s := userstore.UsageSample{SessionID: "17", Username: "alice", Instance: uuid.New(), Legacy: true, StartEstimated: true, Connected: start, ObservedAt: start}
	observe := func(rx, want int64) {
		t.Helper()
		s.RXBytes = rx
		s.ObservedAt = s.ObservedAt.Add(time.Second)
		testutil.NoError(t, userstore.RecordUsageTx(ctx, NewUsageStore(tx), node, []userstore.UsageSample{s, s}))
		_, err := tx.Exec(ctx, `INSERT INTO node_sessions(node_id,session_id,connected_at,start_estimated,bytes_in) VALUES($1,$2,$3,$4,$5)
		 ON CONFLICT(node_id,session_id) DO UPDATE SET connected_at=EXCLUDED.connected_at,start_estimated=EXCLUDED.start_estimated,bytes_in=EXCLUDED.bytes_in`, node, s.SessionID, s.Connected, s.StartEstimated, rx)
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
	s.Instance, s.Connected = uuid.New(), s.ObservedAt.Add(time.Second)
	observe(0, 5) // Cold legacy cache; repeated missing values must not reset it.
	observe(0, 5)
	observe(120, 20)
	observe(0, 20) // Same warm cache: a measured reset to zero.
	observe(7, 27)
	s.Legacy, s.StartEstimated, s.TXMissing = false, false, true
	s.Connected, s.Generation = start.Truncate(time.Minute), "one"
	observe(9, 29) // Refining the start doesn't start a new epoch.
	s.RXMissing = true
	observe(0, 29)
	s.RXMissing = false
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
