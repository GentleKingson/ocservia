package auth

import (
	"context"
	"errors"

	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
	"github.com/google/uuid"
)

func (s *Service) NodeWorkspace(ctx context.Context, nodeID uuid.UUID) (uuid.UUID, error) {
	var workspaceID uuid.UUID
	err := s.withAuthentication(ctx, func(_ *postgres.Tx, store postgres.AuthenticationStore) error {
		var err error
		workspaceID, err = store.NodeWorkspace(ctx, nodeID)
		return err
	})
	return workspaceID, err
}

func (s *Service) OperationWorkspace(ctx context.Context, operationID uuid.UUID) (uuid.UUID, error) {
	var workspaceID uuid.UUID
	err := s.withAuthentication(ctx, func(_ *postgres.Tx, store postgres.AuthenticationStore) error {
		var err error
		workspaceID, err = store.OperationWorkspace(ctx, operationID)
		return err
	})
	return workspaceID, err
}

// AuthorizeMutationTx locks the active administrator session and checks its workspace inside tx.
func AuthorizeMutationTx(ctx context.Context, tx *postgres.Tx, identityID, sessionID, workspaceID uuid.UUID) error {
	if identityID == uuid.Nil || sessionID == uuid.Nil || workspaceID == uuid.Nil {
		return ErrForbidden
	}
	boundWorkspace, err := tx.AuthenticationStore().LockActiveSession(ctx, identityID, sessionID)
	if errors.Is(err, database.ErrNotFound) {
		return ErrForbidden
	}
	if err != nil {
		return err
	}
	if workspaceID != boundWorkspace {
		return ErrForbidden
	}
	return nil
}
