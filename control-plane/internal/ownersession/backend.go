package ownersession

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
	"github.com/jackc/pgx/v5"
)

func (m *Manager) acquire(ctx context.Context, nodeID, connectionID [16]byte) (int64, error) {
	var epoch int64
	err := postgres.WithinRetry(ctx, m.backend, pgx.ReadCommitted, func(tx *postgres.Tx) (err error) {
		epoch, err = tx.ConnectionOwnerStore().Acquire(ctx, nodeID, connectionID)
		return err
	})
	if errors.Is(err, database.ErrCommitUnknown) && m.confirmTerm(ctx, nodeID, connectionID, epoch, true) == nil {
		err = nil
	}
	if err != nil {
		return 0, fmt.Errorf("connectionowner: acquire node session epoch: %w", err)
	}
	return epoch, nil
}

func (m *Manager) release(ctx context.Context, nodeID, connectionID [16]byte, epoch int64) error {
	err := postgres.WithinRetry(ctx, m.backend, pgx.ReadCommitted, func(tx *postgres.Tx) error {
		return tx.ConnectionOwnerStore().Release(ctx, nodeID, connectionID, epoch)
	})
	if errors.Is(err, database.ErrCommitUnknown) && m.confirmTerm(ctx, nodeID, connectionID, epoch, false) == nil {
		err = nil
	}
	if errors.Is(err, database.ErrNotFound) {
		return ErrNotOwner
	}
	return err
}

func (m *Manager) confirmTerm(ctx context.Context, nodeID, connectionID [16]byte, epoch int64, active bool) error {
	check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	state, err := ReadState(check, m.backend, nodeID)
	if err != nil {
		return err
	}
	if state.ConnectionID != connectionID || state.Epoch != epoch || state.Active != active {
		return ErrNotOwner
	}
	return nil
}

func ReadState(ctx context.Context, backend postgres.Database, nodeID [16]byte) (state postgres.OwnerState, err error) {
	err = postgres.Within(ctx, backend, pgx.ReadCommitted, func(tx *postgres.Tx) (err error) {
		state, err = tx.ConnectionOwnerStore().Read(ctx, nodeID)
		return err
	})
	if errors.Is(err, database.ErrNotFound) {
		return postgres.OwnerState{}, fmt.Errorf("%w: node %x", ErrNoOwnerRow, nodeID)
	}
	return
}
