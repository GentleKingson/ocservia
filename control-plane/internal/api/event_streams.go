package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/GentleKingson/ocservia/control-plane/internal/auth"
	"github.com/GentleKingson/ocservia/control-plane/internal/eventstream"
	"github.com/google/uuid"
)

// initEventStreams is called only by NewServer, before ownership is transferred.
func (s *Server) initEventStreams(config eventstream.Config) error {
	manager, err := eventstream.NewManager(config)
	if err != nil {
		return err
	}
	platformHub, err := eventstream.NewHub(config, s.fetchPlatformEvents, s.resolvePlatformEventCursor)
	if err != nil {
		manager.Close()
		return err
	}
	s.eventConfig, s.eventAdmission, s.platformEvents = config, manager, platformHub
	return nil
}

func (s *Server) closeEventStreams() {
	if s.eventAdmission != nil {
		s.eventAdmission.Close()
	}
	if s.platformEvents != nil {
		s.platformEvents.Close()
	}
}

func (s *Server) fetchPlatformEvents(ctx context.Context, scope string, after uint64, limit int) ([]eventstream.Event, error) {
	workspaceID, err := uuid.Parse(scope)
	if err != nil || workspaceID.Version() != 7 {
		return nil, errors.New("event watcher workspace is invalid")
	}
	service := s.transportEvents
	if service == nil {
		return nil, errors.New("platform event source is unavailable")
	}
	events, err := service.StreamEvents(ctx, workspaceID, int64(after), limit)
	if err != nil {
		return nil, err
	}
	result := make([]eventstream.Event, 0, len(events))
	for _, event := range events {
		id, err := uuid.Parse(event.ID)
		if err != nil || id.Version() != 7 {
			return nil, errors.New("stored platform event identifier is invalid")
		}
		data, err := json.Marshal(event)
		if err != nil {
			return nil, err
		}
		if event.Sequence <= 0 {
			return nil, errors.New("stored platform event sequence is invalid")
		}
		result = append(result, eventstream.Event{ID: id, Sequence: uint64(event.Sequence), Data: data})
	}
	return result, nil
}

func (s *Server) resolvePlatformEventCursor(ctx context.Context, scope string, cursor uuid.UUID) (uint64, error) {
	workspaceID, err := uuid.Parse(scope)
	if err != nil || workspaceID.Version() != 7 {
		return 0, eventstream.ErrInvalidCursor
	}
	service := s.transportEvents
	if service == nil {
		return 0, errors.New("platform event source is unavailable")
	}
	sequence, visible, err := service.EventSequenceInWorkspace(ctx, workspaceID, cursor)
	if err != nil {
		return 0, err
	}
	if !visible || (cursor != uuid.Nil && sequence == 0) || sequence < 0 {
		return 0, eventstream.ErrInvalidCursor
	}
	return uint64(sequence), nil
}

func (s *Server) serveEventStream(w http.ResponseWriter, r *http.Request, flusher http.Flusher, after uuid.UUID) {
	config := s.eventConfig
	actor := principal(r)
	lease, err := s.eventAdmission.Acquire(actor.SessionID.String())
	if err != nil {
		s.writeStreamAdmissionError(w, r, config, err)
		return
	}
	defer lease.Release()

	lifetime, err := eventStreamLifetime(config, actor.ExpiresAt, time.Now())
	if err != nil {
		s.writeStreamAdmissionError(w, r, config, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), lifetime)
	defer cancel()
	subscription, err := s.platformEvents.Subscribe(ctx, workspace(r).String(), after)
	if err != nil {
		s.writeStreamAdmissionError(w, r, config, err)
		return
	}
	defer subscription.Close()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
	flusher.Flush()
	_ = controller.SetWriteDeadline(time.Time{})
	keepalive := time.NewTicker(10 * time.Second)
	revalidate := time.NewTicker(config.RevalidateInterval)
	defer keepalive.Stop()
	defer revalidate.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-subscription.Done:
			return
		case event, ok := <-subscription.Events:
			if !ok {
				return
			}
			_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := fmt.Fprintf(w, "id: %s\nevent: platform\ndata: %s\n\n", event.ID, event.Data); err != nil {
				return
			}
			flusher.Flush()
			_ = controller.SetWriteDeadline(time.Time{})
		case <-keepalive.C:
			_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
			_ = controller.SetWriteDeadline(time.Time{})
		case <-revalidate.C:
			if !s.revalidateEventStream(ctx, r, actor) {
				s.logger.WarnContext(ctx, "event stream authorization revoked", "request_id", requestID(r))
				return
			}
		}
	}
}

func eventStreamLifetime(config eventstream.Config, sessionExpiresAt, now time.Time) (time.Duration, error) {
	lifetime := config.MaxLifetime
	if sessionExpiresAt.IsZero() {
		return lifetime, nil
	}
	remaining := sessionExpiresAt.Sub(now)
	if remaining <= 0 {
		return 0, auth.ErrUnauthenticated
	}
	if remaining < lifetime {
		lifetime = remaining
	}
	return lifetime, nil
}

func eventStreamCursor(r *http.Request) (uuid.UUID, bool) {
	cursor := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if cursor == "" {
		cursor = strings.TrimSpace(r.URL.Query().Get("after"))
		if cursor == "latest" {
			return uuid.Nil, true
		}
	}
	return parseOptionalUUIDv7(cursor)
}

func (s *Server) revalidateEventStream(ctx context.Context, request *http.Request, expected auth.Principal) bool {
	copy := request.Clone(ctx)
	current, err := s.authenticate(copy)
	if err != nil || current.IdentityID != expected.IdentityID || current.SessionID != expected.SessionID {
		return false
	}
	scope, err := s.authorizeRoute(copy, current)
	return err == nil && scope.workspace == workspace(request)
}

func (s *Server) writeStreamAdmissionError(w http.ResponseWriter, r *http.Request, config eventstream.Config, err error) {
	w.Header().Set("Retry-After", strconv.Itoa(int((config.RetryAfter+time.Second-1)/time.Second)))
	if errors.Is(err, eventstream.ErrInvalidCursor) {
		w.Header().Del("Retry-After")
		writeProblem(w, r, http.StatusBadRequest, "https://ocservia.dev/problems/invalid-cursor", "Cursor is invalid", "the event cursor is no longer visible; rebuild state from REST and reconnect with after=latest")
		return
	}
	if errors.Is(err, eventstream.ErrGlobalLimit) || errors.Is(err, eventstream.ErrWatcherLimit) || errors.Is(err, eventstream.ErrDatabaseBackoff) || errors.Is(err, eventstream.ErrClosed) {
		writeProblem(w, r, http.StatusServiceUnavailable, "https://ocservia.dev/problems/event-stream-overloaded", "Event stream unavailable", "event stream capacity is temporarily unavailable")
		return
	}
	if errors.Is(err, auth.ErrUnauthenticated) {
		writeProblem(w, r, http.StatusUnauthorized, "https://ocservia.dev/problems/unauthenticated", "Authentication required", "the authenticated session has expired")
		return
	}
	if errors.Is(err, eventstream.ErrIdentityLimit) || errors.Is(err, eventstream.ErrSessionLimit) {
		writeProblem(w, r, http.StatusTooManyRequests, "https://ocservia.dev/problems/event-stream-limit", "Event stream limit reached", "the administrator or session event stream limit was reached")
		return
	}
	s.logger.ErrorContext(r.Context(), "position platform event stream", "error", err)
	writeProblem(w, r, http.StatusServiceUnavailable, "https://ocservia.dev/problems/event-stream-unavailable", "Event stream unavailable", "events are temporarily unavailable")
}
