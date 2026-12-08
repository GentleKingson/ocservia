package eventstream

import (
	"errors"
	"sync"
	"time"
)

var (
	ErrGlobalLimit   = errors.New("global event stream capacity reached")
	ErrIdentityLimit = errors.New("identity event stream capacity reached")
	ErrSessionLimit  = errors.New("session event stream capacity reached")
	ErrClosed        = errors.New("event stream manager is closed")
)

// Config bounds every stream, watcher, and subscriber-owned queue. The
// defaults reserve database connections for ordinary API traffic: watchers
// poll using short-lived queries and can never outnumber GlobalStreams.
type Config struct {
	GlobalStreams      int
	IdentityStreams    int
	SessionStreams     int
	Watchers           int
	SubscriberQueue    int
	PollInterval       time.Duration
	DatabaseMaxBackoff time.Duration
	MaxLifetime        time.Duration
	RevalidateInterval time.Duration
	RetryAfter         time.Duration
}

func DefaultConfig() Config {
	return Config{
		GlobalStreams: 128, IdentityStreams: 8, SessionStreams: 4,
		Watchers:        64,
		SubscriberQueue: 128, PollInterval: 250 * time.Millisecond,
		DatabaseMaxBackoff: 10 * time.Second, MaxLifetime: 30 * time.Minute,
		RevalidateInterval: 30 * time.Second, RetryAfter: 5 * time.Second,
	}
}

func (c Config) Validate() error {
	if c.GlobalStreams < 1 || c.GlobalStreams > 4096 ||
		c.IdentityStreams < 1 || c.IdentityStreams > c.GlobalStreams ||
		c.SessionStreams < 1 || c.SessionStreams > c.IdentityStreams ||
		c.Watchers < 1 || c.Watchers > c.GlobalStreams ||
		c.SubscriberQueue < 8 || c.SubscriberQueue > 4096 ||
		c.PollInterval < 100*time.Millisecond || c.PollInterval > 5*time.Second ||
		c.DatabaseMaxBackoff < c.PollInterval || c.DatabaseMaxBackoff > time.Minute ||
		c.MaxLifetime < time.Minute || c.MaxLifetime > 24*time.Hour ||
		c.RevalidateInterval < 5*time.Second || c.RevalidateInterval > c.MaxLifetime ||
		c.RetryAfter < time.Second || c.RetryAfter > time.Minute {
		return errors.New("event stream configuration is outside the safe range")
	}
	return nil
}

type Manager struct {
	mu       sync.Mutex
	config   Config
	closed   bool
	active   int // All admitted streams belong to the bootstrap administrator.
	sessions map[string]int
}

func NewManager(config Config) (*Manager, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return &Manager{config: config, sessions: make(map[string]int)}, nil
}

func (m *Manager) Acquire(session string) (*Lease, error) {
	if session == "" {
		return nil, errors.New("event stream session is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, ErrClosed
	}
	if m.active >= m.config.GlobalStreams {
		return nil, ErrGlobalLimit
	}
	if m.active >= m.config.IdentityStreams {
		return nil, ErrIdentityLimit
	}
	if m.sessions[session] >= m.config.SessionStreams {
		return nil, ErrSessionLimit
	}
	m.active++
	m.sessions[session]++
	return &Lease{manager: m, session: session}, nil
}

func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
}

type Lease struct {
	once    sync.Once
	manager *Manager
	session string
}

func (l *Lease) Release() {
	if l == nil || l.manager == nil {
		return
	}
	l.once.Do(func() {
		m := l.manager
		m.mu.Lock()
		defer m.mu.Unlock()
		m.active--
		if m.sessions[l.session] == 1 {
			delete(m.sessions, l.session)
		} else {
			m.sessions[l.session]--
		}
	})
}
