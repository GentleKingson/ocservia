package transportevents

import (
	"context"
	"errors"
	"fmt"

	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
	"github.com/GentleKingson/ocservia/control-plane/internal/transportclient"
	"github.com/google/uuid"
)

const (
	ListEventsAscending  = "asc"
	ListEventsDescending = "desc"
)

func (s *Service) ListEventsInWorkspace(ctx context.Context, workspace, after uuid.UUID, limit int, order string) ([]Event, bool, error) {
	if limit < 1 || limit > 200 {
		return nil, false, errors.New("event page size must be between 1 and 200")
	}
	if order != ListEventsAscending && order != ListEventsDescending {
		return nil, false, errors.New("event order must be asc or desc")
	}
	var events []Event
	err := postgres.Within(ctx, s.backend, database.ReadCommitted, func(tx *postgres.Tx) (err error) {
		events, err = tx.TransportEventStore().Events(ctx, workspace, after, limit+1, order == ListEventsDescending)
		return err
	})
	if err != nil {
		return nil, false, fmt.Errorf("list transport events: %w", err)
	}
	more := len(events) > limit
	if more {
		events = events[:limit]
	}
	return events, more, nil
}

func (s *Service) EventSequenceInWorkspace(ctx context.Context, workspace, event uuid.UUID) (int64, bool, error) {
	if workspace == uuid.Nil || event == uuid.Nil {
		return 0, false, nil
	}
	var sequence int64
	err := postgres.Within(ctx, s.backend, database.ReadCommitted, func(tx *postgres.Tx) (err error) {
		sequence, err = tx.TransportEventStore().EventSequence(ctx, workspace, event)
		return err
	})
	if errors.Is(err, database.ErrNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("resolve transport event cursor: %w", err)
	}
	return sequence, true, nil
}

func (s *Service) ReconcileEventGap(ctx context.Context, readConnection transportclient.NodeConnectionReader) error {
	var applyGap func(context.Context, *postgres.Tx) error
	if s.gapHook != nil {
		var err error
		applyGap, err = s.gapHook(ctx, readConnection)
		if err != nil {
			return err
		}
	}
	return postgres.Within(ctx, s.backend, database.ReadCommitted, func(tx *postgres.Tx) error {
		if err := tx.TransportEventStore().InvalidateCursor(ctx); err != nil {
			return fmt.Errorf("invalidate transport cursor after event gap: %w", err)
		}
		if applyGap != nil {
			return applyGap(ctx, tx)
		}
		return nil
	})
}
