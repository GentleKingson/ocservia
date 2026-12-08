package eventstream

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/GentleKingson/ocservia/control-plane/internal/testutil"
	"github.com/google/uuid"
)

func rejectNonNilCursor(_ context.Context, _ string, cursor uuid.UUID) (uint64, error) {
	if cursor != uuid.Nil {
		return 0, ErrInvalidCursor
	}
	return 0, nil
}

func TestSubscribersShareOnePollingWatcher(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		config := DefaultConfig()
		config.PollInterval = 100 * time.Millisecond
		var queries atomic.Uint64
		hub, err := NewHub(config, func(context.Context, string, uint64, int) ([]Event, error) {
			queries.Add(1)
			return nil, nil
		}, rejectNonNilCursor)
		testutil.NoError(t, err)
		defer hub.Close()

		var subs []*Subscription
		for range 8 {
			sub, err := hub.Subscribe(t.Context(), "workspace-a", uuid.Nil)
			testutil.NoError(t, err)
			subs = append(subs, sub)
		}
		if hub.Snapshot().Watchers != 1 {
			t.Fatalf("watchers=%d, want 1", hub.Snapshot().Watchers)
		}
		time.Sleep(350 * time.Millisecond)
		synctest.Wait()
		if count := queries.Load(); count < 2 || count > 5 {
			t.Fatalf("shared poll queries = %d, want 2..5", count)
		}
		for _, sub := range subs {
			sub.Close()
		}
		synctest.Wait()
		if hub.Snapshot().Watchers != 0 {
			t.Fatalf("watchers=%d after close", hub.Snapshot().Watchers)
		}
	})
}

func TestSlowConsumerDisconnectedWithoutBlockingPeer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		config := DefaultConfig()
		config.PollInterval = 100 * time.Millisecond
		config.SubscriberQueue = 8
		var seq atomic.Uint64
		hub, err := NewHub(config, func(context.Context, string, uint64, int) ([]Event, error) {
			events := make([]Event, 0, 8)
			for range 8 {
				n := seq.Add(1)
				events = append(events, Event{ID: uuid.Must(uuid.NewV7()), Sequence: n, Data: []byte(fmt.Sprintf("%d", n))})
			}
			return events, nil
		}, rejectNonNilCursor)
		testutil.NoError(t, err)
		defer hub.Close()

		slow, err := hub.Subscribe(t.Context(), "scope", uuid.Nil)
		testutil.NoError(t, err)
		defer slow.Close()
		fast, err := hub.Subscribe(t.Context(), "scope", uuid.Nil)
		testutil.NoError(t, err)
		defer fast.Close()

		for range 16 {
			<-fast.Events
		}
		if err := <-slow.Done; !errors.Is(err, ErrSlowConsumer) {
			t.Fatalf("slow consumer error = %v", err)
		}
	})
}

func TestDatabaseFailureBacksOffAndCursorRecovers(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		config := DefaultConfig()
		config.PollInterval = 100 * time.Millisecond
		config.DatabaseMaxBackoff = 400 * time.Millisecond
		var fail atomic.Bool
		var eventID atomic.Value
		fail.Store(true)
		hub, err := NewHub(config, func(_ context.Context, _ string, after uint64, _ int) ([]Event, error) {
			if fail.Load() {
				return nil, errors.New("database paused")
			}
			id, _ := eventID.Load().(uuid.UUID)
			if id == uuid.Nil || after >= 1 {
				return nil, nil
			}
			return []Event{{ID: id, Sequence: 1, Data: []byte("recovered")}}, nil
		}, rejectNonNilCursor)
		testutil.NoError(t, err)
		defer hub.Close()

		sub, err := hub.Subscribe(t.Context(), "scope", uuid.Nil)
		testutil.NoError(t, err)
		defer sub.Close()
		time.Sleep(150 * time.Millisecond)
		synctest.Wait()
		if _, err := hub.Subscribe(t.Context(), "scope", uuid.Nil); !errors.Is(err, ErrDatabaseBackoff) {
			t.Fatalf("expected ErrDatabaseBackoff, got %v", err)
		}
		id := uuid.Must(uuid.NewV7())
		eventID.Store(id)
		fail.Store(false)
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		if ev := <-sub.Events; ev.ID != id {
			t.Fatalf("recovered event = %s, want %s", ev.ID, id)
		}
	})
}

func TestLatestAndLaggingReconnectShareWatcherWithoutGaps(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var events [5]Event
		for i := range events {
			events[i] = Event{ID: uuid.Must(uuid.NewV7()), Sequence: uint64(i + 1)}
		}
		var committed, expired atomic.Uint64
		committed.Store(3)
		fetch := func(_ context.Context, _ string, after uint64, limit int) ([]Event, error) {
			return events[after:min(after+uint64(limit), committed.Load())], nil
		}
		resolve := func(_ context.Context, _ string, cursor uuid.UUID) (uint64, error) {
			if cursor == uuid.Nil {
				return committed.Load(), nil
			}
			for _, ev := range events[:committed.Load()] {
				if ev.ID == cursor && ev.Sequence > expired.Load() {
					return ev.Sequence, nil
				}
			}
			return 0, ErrInvalidCursor
		}
		hub, err := NewHub(DefaultConfig(), fetch, resolve)
		testutil.NoError(t, err)
		defer hub.Close()

		live, err := hub.Subscribe(t.Context(), "ws", uuid.Nil)
		testutil.NoError(t, err)
		defer live.Close()
		firstID := events[0].ID
		lagging, err := hub.Subscribe(t.Context(), "ws", firstID)
		testutil.NoError(t, err)
		defer lagging.Close()
		committed.Store(4)
		latest, err := hub.Subscribe(t.Context(), "ws", uuid.Nil)
		testutil.NoError(t, err)
		defer latest.Close()
		committed.Store(5)
		if ev := <-live.Events; ev.Sequence != 4 {
			t.Fatalf("initial latest subscriber received %d instead of 4", ev.Sequence)
		}
		if ev := <-latest.Events; ev.Sequence != 5 {
			t.Fatalf("latest subscriber joining a lagging watcher received %d instead of 5", ev.Sequence)
		}
		for want := uint64(2); want <= 5; want++ {
			if ev := <-lagging.Events; ev.Sequence != want {
				t.Fatalf("lagging seq=%d want %d", ev.Sequence, want)
			}
		}
		expired.Store(1)
		if _, err := hub.Subscribe(t.Context(), "ws", firstID); !errors.Is(err, ErrInvalidCursor) {
			t.Fatalf("expired cursor was not rejected: %v", err)
		}
	})
}
