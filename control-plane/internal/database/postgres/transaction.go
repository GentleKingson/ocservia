package postgres

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	"github.com/jackc/pgx/v5"
)

// Within never retries a business callback. Cleanup must work even after the
// request is cancelled, and also runs when the callback panics.
func Within(ctx context.Context, db Database, isolation pgx.TxIsoLevel, change func(*Tx) error) error {
	tx, err := Begin(ctx, db, isolation)
	if err != nil {
		return err
	}
	defer tx.Cleanup()
	if err := change(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Cleanup rolls back an open transaction independently of the request context.
func (t *Tx) Cleanup() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return t.Rollback(ctx)
}

// WithinRetry is opt-in for database-only coordination work. The callback must
// reset attempt-local results and must never perform transport or other external
// mutations. An unknown commit is returned for domain-specific record readback,
// never replayed. Within intentionally retains its no-retry contract.
func WithinRetry(ctx context.Context, backend Database, isolation pgx.TxIsoLevel, change func(*Tx) error) error {
	for attempt := 0; ; attempt++ {
		err, retry := retryAttempt(ctx, backend, isolation, change)
		if !retry || attempt == 2 {
			return err
		}
		delay := 10 * time.Millisecond << attempt
		timer := time.NewTimer(delay + rand.N(delay))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func retryAttempt(ctx context.Context, backend Database, isolation pgx.TxIsoLevel, change func(*Tx) error) (err error, retry bool) {
	tx, err := Begin(ctx, backend, isolation)
	if err != nil {
		return err, false
	}
	committing := false
	defer func() {
		rollback := tx.Cleanup()
		// PostgreSQL aborts a deadlock victim's entire transaction; other
		// serialization failures require an acknowledged rollback before retry.
		retry = errors.Is(err, database.ErrDeadlock) || errors.Is(err, database.ErrSerialization) && rollback == nil
		if committing && err != nil && !retry && !errors.Is(err, database.ErrTxAborted) {
			err = errors.Join(database.ErrCommitUnknown, err)
		}
	}()
	if err = change(tx); err != nil {
		return err, false
	}
	committing = true
	return tx.Commit(ctx), false
}
