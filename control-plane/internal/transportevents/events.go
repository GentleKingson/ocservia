package transportevents

import (
	"context"
	"errors"
	"fmt"

	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
	"github.com/GentleKingson/ocservia/control-plane/internal/transportclient"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
	err := postgres.Within(ctx, s.backend, pgx.ReadCommitted, func(tx *postgres.Tx) (err error) {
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

func (s *Service) StreamEvents(ctx context.Context, workspace uuid.UUID, after int64, limit int) (events []Event, err error) {
	err = postgres.Within(ctx, s.backend, pgx.ReadCommitted, func(tx *postgres.Tx) (err error) {
		events, err = tx.TransportEventStore().StreamEvents(ctx, workspace, after, limit)
		return err
	})
	return events, err
}

// EventSequenceInWorkspace resolves a scoped cursor, or the global committed
// high-water when event is nil (zero if there are no events).
func (s *Service) EventSequenceInWorkspace(ctx context.Context, workspace, event uuid.UUID) (int64, bool, error) {
	var sequence int64
	err := postgres.Within(ctx, s.backend, pgx.ReadCommitted, func(tx *postgres.Tx) (err error) {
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

func (s *Service) ReconcileEventGap(ctx context.Context, _ transportclient.NodeConnectionReader) error {
	return postgres.Within(ctx, s.backend, pgx.ReadCommitted, func(tx *postgres.Tx) error {
		if err := tx.TransportEventStore().InvalidateCursor(ctx); err != nil {
			return fmt.Errorf("invalidate transport cursor after event gap: %w", err)
		}
		return nil
	})
}
