package operations

import (
	"context"
	"errors"

	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"

	"github.com/google/uuid"
)

var ErrBacklogExceeded = errors.New("remote command backlog limit reached")

const (
	maxNodeBacklog      = 500
	maxWorkspaceBacklog = 5000
)

// availableCommandSlots serializes dispatch reservations and returns the
// number of slots that may be leased without exceeding the environment-wide
// limit.
func availableCommandSlots(ctx context.Context, tx *postgres.Tx, limit int) (int, error) {
	if limit < 1 {
		return 0, nil
	}
	store := tx.CommandLimitStore()
	if err := store.LockAdmission(ctx); err != nil {
		return 0, err
	}
	active, err := store.Active(ctx, limit)
	if err != nil {
		return 0, err
	}
	if active >= limit {
		return 0, nil
	}
	return limit - active, nil
}

// reserveCommandBacklog bounds durable queued work independently from execution
// concurrency so offline nodes cannot consume dispatch slots or unbounded DB.
func reserveCommandBacklog(ctx context.Context, tx *postgres.Tx, workspaceID, nodeID uuid.UUID) error {
	store := tx.CommandLimitStore()
	if err := store.LockBacklog(ctx); err != nil {
		return err
	}
	nodeCount, err := store.NodeBacklog(ctx, nodeID, maxNodeBacklog)
	if err != nil {
		return err
	}
	if nodeCount >= maxNodeBacklog {
		return ErrBacklogExceeded
	}
	workspaceCount, err := store.WorkspaceBacklog(ctx, workspaceID, maxWorkspaceBacklog)
	if err != nil {
		return err
	}
	if workspaceCount >= maxWorkspaceBacklog {
		return ErrBacklogExceeded
	}
	return nil
}
