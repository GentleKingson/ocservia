package eventstream

import (
	"context"
	"errors"
	mathrand "math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

var (
	ErrWatcherLimit    = errors.New("event watcher capacity reached")
	ErrDatabaseBackoff = errors.New("event watcher database backoff is active")
	ErrSlowConsumer    = errors.New("event stream subscriber queue overflowed")
	ErrInvalidCursor   = errors.New("event stream cursor is not visible in this scope")
)

const (
	watcherPageSize            = 100
	defaultWatcherFetchTimeout = 5 * time.Second
)

type Event struct {
	ID       uuid.UUID
	Sequence uint64
	// Data holds immutable read-only payload bytes shared across subscribers.
	Data []byte
}

type FetchFunc func(context.Context, string, uint64, int) ([]Event, error)

// ResolveFunc returns the committed high-water when the UUID is nil.
type ResolveFunc func(context.Context, string, uuid.UUID) (uint64, error)

type HubSnapshot struct {
	Watchers                int64
	UnhealthyWatchers       int64
	Queries                 uint64
	SlowConsumerDisconnects uint64
	DatabaseBackoff         time.Duration
}

type Hub struct {
	ctx          context.Context
	cancel       context.CancelFunc
	config       Config
	fetch        FetchFunc
	resolve      ResolveFunc
	fetchTimeout time.Duration
	mu           sync.Mutex
	watchers     map[string]*watcher
	closed       bool
	metrics      hubMetrics
}

func (h *Hub) queryTimeout() time.Duration {
	if h.fetchTimeout > 0 {
		return h.fetchTimeout
	}
	return defaultWatcherFetchTimeout
}

type hubMetrics struct {
	watchers      atomic.Int64
	unhealthy     atomic.Int64
	queries       atomic.Uint64
	slowConsumers atomic.Uint64
	backoffNanos  atomic.Int64
}

func NewHub(config Config, fetch FetchFunc, resolve ResolveFunc) (*Hub, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if fetch == nil {
		return nil, errors.New("event source is required")
	}
	if resolve == nil {
		return nil, errors.New("event cursor resolver is required")
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Hub{ctx: ctx, cancel: cancel, config: config, fetch: fetch, resolve: resolve, watchers: make(map[string]*watcher)}, nil
}

func (h *Hub) Subscribe(ctx context.Context, scope string, after uuid.UUID) (*Subscription, error) {
	if scope == "" {
		return nil, errors.New("event watcher scope is required")
	}
	requestCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(h.ctx, cancel)
	defer stop()
	defer cancel()
	for attempts := 0; attempts < 2; attempts++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		w, err := h.watcher(scope)
		if err != nil {
			return nil, err
		}
		request := subscribeRequest{ctx: requestCtx, after: after, response: make(chan subscribeResponse)}
		select {
		case w.subscribe <- request:
		case <-w.done:
			continue
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-h.ctx.Done():
			return nil, ErrClosed
		}
		select {
		case response := <-request.response:
			return response.subscription, response.err
		case <-w.done:
			continue
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-h.ctx.Done():
			return nil, ErrClosed
		}
	}
	return nil, ErrClosed
}

func (h *Hub) watcher(scope string) (*watcher, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrClosed
	}
	if existing := h.watchers[scope]; existing != nil {
		return existing, nil
	}
	if len(h.watchers) >= h.config.Watchers {
		return nil, ErrWatcherLimit
	}
	ctx, cancel := context.WithCancel(h.ctx)
	w := &watcher{
		hub: h, scope: scope, ctx: ctx, cancel: cancel,
		subscribe: make(chan subscribeRequest), unsubscribe: make(chan uint64), done: make(chan struct{}),
		subscribers: make(map[uint64]*subscriber),
		backoff:     h.config.PollInterval,
	}
	h.watchers[scope] = w
	h.metrics.watchers.Add(1)
	go w.run()
	return w, nil
}

func (h *Hub) remove(scope string, target *watcher) {
	h.mu.Lock()
	if h.watchers[scope] == target {
		delete(h.watchers, scope)
		h.metrics.watchers.Add(-1)
	}
	h.mu.Unlock()
}

func (h *Hub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	h.cancel()
	watchers := make([]*watcher, 0, len(h.watchers))
	for _, w := range h.watchers {
		watchers = append(watchers, w)
	}
	h.mu.Unlock()
	for _, w := range watchers {
		<-w.done
	}
}

func (h *Hub) Snapshot() HubSnapshot {
	return HubSnapshot{
		Watchers: h.metrics.watchers.Load(), Queries: h.metrics.queries.Load(),
		UnhealthyWatchers:       h.metrics.unhealthy.Load(),
		SlowConsumerDisconnects: h.metrics.slowConsumers.Load(),
		DatabaseBackoff:         time.Duration(h.metrics.backoffNanos.Load()),
	}
}

type subscribeRequest struct {
	ctx      context.Context
	after    uuid.UUID
	response chan subscribeResponse
}

type subscribeResponse struct {
	subscription *Subscription
	err          error
}

type subscriber struct {
	id         uint64
	sequence   uint64
	catchingUp bool
	events     chan Event
	done       chan error
	once       sync.Once
}

func (s *subscriber) finish(err error) {
	s.once.Do(func() {
		if err != nil {
			s.done <- err
		}
		close(s.done)
		close(s.events)
	})
}

type Subscription struct {
	Events <-chan Event
	Done   <-chan error
	once   sync.Once
	close  func()
}

func (s *Subscription) Close() {
	if s == nil || s.close == nil {
		return
	}
	s.once.Do(s.close)
}

type watcher struct {
	hub         *Hub
	scope       string
	ctx         context.Context
	cancel      context.CancelFunc
	subscribe   chan subscribeRequest
	unsubscribe chan uint64
	done        chan struct{}
	subscribers map[uint64]*subscriber
	nextID      uint64
	// The watcher fetch cursor and each subscriber's delivered sequence are
	// independent so reconnect replay cannot be skipped by shared fan-out.
	cursor       uint64
	backoff      time.Duration
	backoffUntil time.Time
	unhealthy    bool
}

func (w *watcher) run() {
	defer func() {
		if w.unhealthy {
			if w.hub.metrics.unhealthy.Add(-1) == 0 {
				w.hub.metrics.backoffNanos.Store(0)
			}
		}
		w.cancel()
		for _, subscriber := range w.subscribers {
			subscriber.finish(ErrClosed)
		}
		w.hub.remove(w.scope, w)
		close(w.done)
	}()
	timer := time.NewTimer(w.hub.config.PollInterval)
	defer timer.Stop()
	poll := timer.C
	for {
		select {
		case <-w.ctx.Done():
			return
		case request := <-w.subscribe:
			var subscriber *subscriber
			var err error
			if !w.backoffUntil.IsZero() && time.Now().Before(w.backoffUntil) {
				err = ErrDatabaseBackoff
			} else {
				subscriber, err = w.add(request)
			}
			response := subscribeResponse{err: err}
			if subscriber != nil {
				response.subscription = w.subscription(subscriber)
			}
			select {
			case request.response <- response:
			case <-request.ctx.Done():
				if subscriber != nil {
					delete(w.subscribers, subscriber.id)
					subscriber.finish(nil)
				}
			case <-w.ctx.Done():
				return
			}
		case id := <-w.unsubscribe:
			if subscriber := w.subscribers[id]; subscriber != nil {
				delete(w.subscribers, id)
				subscriber.finish(nil)
			}
			if len(w.subscribers) == 0 {
				return
			}
		case <-poll:
			if len(w.subscribers) == 0 {
				return
			}
			if err := w.poll(); err != nil {
				if !w.unhealthy {
					w.unhealthy = true
					w.hub.metrics.unhealthy.Add(1)
				}
				delay := w.nextBackoff()
				w.backoffUntil = time.Now().Add(delay)
				poll = resetTimer(timer, delay)
				continue
			}
			w.backoff = w.hub.config.PollInterval
			w.backoffUntil = time.Time{}
			if w.unhealthy {
				w.unhealthy = false
				if w.hub.metrics.unhealthy.Add(-1) == 0 {
					w.hub.metrics.backoffNanos.Store(0)
				}
			} else if w.hub.metrics.unhealthy.Load() == 0 {
				w.hub.metrics.backoffNanos.Store(0)
			}
			if len(w.subscribers) == 0 {
				return
			}
			poll = resetTimer(timer, w.hub.config.PollInterval)
		}
	}
}

func (w *watcher) add(request subscribeRequest) (*subscriber, error) {
	if err := request.ctx.Err(); err != nil {
		return nil, err
	}
	// Resolve inside the watcher loop: an event committed after this sample
	// stays eligible for delivery, even if the shared watcher was lagging.
	ctx, cancel := context.WithTimeout(request.ctx, w.hub.queryTimeout())
	defer cancel()
	w.hub.metrics.queries.Add(1)
	sequence, err := w.hub.resolve(ctx, w.scope, request.after)
	if err != nil {
		return nil, err
	}
	if err := request.ctx.Err(); err != nil {
		return nil, err
	}
	w.nextID++
	subscriber := &subscriber{
		id: w.nextID, sequence: sequence,
		events: make(chan Event, w.hub.config.SubscriberQueue), done: make(chan error, 1),
	}
	if len(w.subscribers) == 0 {
		w.cursor = sequence
	} else if sequence < w.cursor && request.after != uuid.Nil {
		// Isolate lagging reconnect replay to this subscriber instead of
		// rewinding the shared live cursor for already-caught-up peers.
		subscriber.catchingUp = true
	}
	w.subscribers[subscriber.id] = subscriber
	return subscriber, nil
}

func (w *watcher) subscription(subscriber *subscriber) *Subscription {
	return &Subscription{
		Events: subscriber.events, Done: subscriber.done,
		close: func() {
			select {
			case w.unsubscribe <- subscriber.id:
			case <-w.done:
			case <-w.ctx.Done():
			}
		},
	}
}

func (w *watcher) fetchPage(cursor uint64) ([]Event, error) {
	w.hub.metrics.queries.Add(1)
	ctx, cancel := context.WithTimeout(w.ctx, w.hub.queryTimeout())
	defer cancel()
	return w.hub.fetch(ctx, w.scope, cursor, watcherPageSize)
}

func (w *watcher) sendOrDisconnect(id uint64, sub *subscriber, event Event) bool {
	select {
	case sub.events <- event:
		sub.sequence = event.Sequence
		return true
	default:
		delete(w.subscribers, id)
		w.hub.metrics.slowConsumers.Add(1)
		sub.finish(ErrSlowConsumer)
		return false
	}
}

func (w *watcher) poll() error {
	events, err := w.fetchPage(w.cursor)
	if err != nil {
		return err
	}
	for _, event := range events {
		if event.ID == uuid.Nil || event.Sequence <= w.cursor {
			return errors.New("event source returned a non-advancing durable cursor")
		}
		w.cursor = event.Sequence
		for id, subscriber := range w.subscribers {
			if !subscriber.catchingUp && event.Sequence > subscriber.sequence {
				w.sendOrDisconnect(id, subscriber, event)
			}
		}
	}
	for id, subscriber := range w.subscribers {
		if subscriber.catchingUp {
			if err := w.pollCatchup(id, subscriber); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *watcher) pollCatchup(id uint64, subscriber *subscriber) error {
	events, err := w.fetchPage(subscriber.sequence)
	if err != nil {
		return err
	}
	for _, event := range events {
		if event.ID == uuid.Nil || event.Sequence <= subscriber.sequence {
			return errors.New("event source returned a non-advancing durable cursor")
		}
		// Never advance past the live watcher cursor during catch-up; once the
		// subscriber reaches the live cursor, hand it off to shared live fanout
		// so all peers observe newer events together.
		if event.Sequence > w.cursor {
			subscriber.catchingUp = false
			return nil
		}
		if !w.sendOrDisconnect(id, subscriber, event) {
			return nil
		}
		if subscriber.sequence == w.cursor {
			subscriber.catchingUp = false
			return nil
		}
	}
	if len(events) < watcherPageSize {
		subscriber.catchingUp = false
	}
	return nil
}

func (w *watcher) nextBackoff() time.Duration {
	next := w.backoff * 2
	if next < w.hub.config.PollInterval {
		next = w.hub.config.PollInterval
	}
	if next > w.hub.config.DatabaseMaxBackoff {
		next = w.hub.config.DatabaseMaxBackoff
	}
	// A fixed 20 percent window spreads retries after a database outage.
	window := next / 5
	if window > 0 {
		next = next - window + time.Duration(mathrand.Uint64N(uint64(2*window)+1))
	}
	if next > w.hub.config.DatabaseMaxBackoff {
		next = w.hub.config.DatabaseMaxBackoff
	}
	w.backoff = next
	w.hub.metrics.backoffNanos.Store(int64(next))
	return next
}

func resetTimer(timer *time.Timer, duration time.Duration) <-chan time.Time {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(duration)
	return timer.C
}
