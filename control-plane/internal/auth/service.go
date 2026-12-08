package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/GentleKingson/ocservia/control-plane/internal/authstore"
	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const SessionCookieName = "__Host-ocservia_session"

var (
	ErrUnauthenticated = errors.New("principal is not authenticated")
	ErrForbidden       = errors.New("authorization denied")
)

type Config struct {
	SessionKey []byte
	SessionTTL time.Duration
}

type Service struct {
	backend       postgres.Database
	aead          cipher.AEAD
	accountLogKey []byte
	sessionTTL    time.Duration
	now           func() time.Time
	random        io.Reader
}

type Principal struct {
	IdentityID uuid.UUID
	SessionID  uuid.UUID
	Subject    string
	Issuer     string
	Workspace  authstore.Workspace
	ExpiresAt  time.Time
}

type sessionEnvelope struct {
	SessionID, IdentityID string
	ExpiresAt             time.Time
}

// New constructs a Local authentication and single-admin workspace authorization service.
func New(backend postgres.Database, cfg Config) (*Service, error) {
	if backend == nil || len(cfg.SessionKey) != 32 || cfg.SessionTTL < time.Minute || cfg.SessionTTL > 24*time.Hour {
		return nil, errors.New("invalid authentication configuration")
	}
	block, err := aes.NewCipher(cfg.SessionKey)
	if err != nil {
		return nil, fmt.Errorf("configure session encryption: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("configure session encryption: %w", err)
	}
	return &Service{
		accountLogKey: deriveAccountLogKey(cfg.SessionKey),
		backend:       backend,
		aead:          aead,
		sessionTTL:    cfg.SessionTTL,
		now:           func() time.Time { return time.Now().UTC() },
		random:        rand.Reader,
	}, nil
}

func (s *Service) Authenticate(ctx context.Context, cookie *http.Cookie) (Principal, error) {
	var envelope sessionEnvelope
	if cookie == nil || s.open(cookie.Value, &envelope) != nil || s.now().After(envelope.ExpiresAt) {
		return Principal{}, ErrUnauthenticated
	}
	sessionID, err := uuid.Parse(envelope.SessionID)
	if err != nil {
		return Principal{}, ErrUnauthenticated
	}
	identityID, err := uuid.Parse(envelope.IdentityID)
	if err != nil {
		return Principal{}, ErrUnauthenticated
	}
	principal := Principal{SessionID: sessionID, IdentityID: identityID, Issuer: LocalIssuer}
	err = s.withAuthentication(ctx, func(_ *postgres.Tx, store postgres.AuthenticationStore) error {
		session, err := store.Session(ctx, sessionID, identityID)
		if err != nil {
			return err
		}
		principal.Subject, principal.Workspace = session.Subject, session.Workspace
		principal.ExpiresAt = session.ExpiresAt
		if envelope.ExpiresAt.Before(principal.ExpiresAt) {
			principal.ExpiresAt = envelope.ExpiresAt
		}
		return nil
	})
	if err != nil {
		return Principal{}, ErrUnauthenticated
	}
	return principal, nil
}

func (s *Service) Logout(ctx context.Context, principal Principal) error {
	return s.withAuthentication(ctx, func(_ *postgres.Tx, store postgres.AuthenticationStore) error {
		return store.RevokeSession(ctx, principal.SessionID, principal.IdentityID)
	})
}

func (s *Service) createSession(ctx context.Context, subject string, local localCredential) (*http.Cookie, Principal, error) {
	sessionID := uuid.Must(uuid.NewV7())
	identityID := local.identityID
	now := s.now()
	expires := now.Add(s.sessionTTL)
	err := s.withAuthentication(ctx, func(_ *postgres.Tx, store postgres.AuthenticationStore) error {
		err := store.LockCredential(ctx, identityID, subject, local.passwordHash)
		if errors.Is(err, database.ErrNotFound) {
			return ErrUnauthenticated
		}
		if err != nil {
			return err
		}
		cleared, err := store.ClearAttempt(ctx, subject, local.attemptLease)
		if err != nil {
			return err
		}
		if !cleared {
			return ErrUnauthenticated
		}
		return store.InsertSession(ctx, sessionID, identityID, expires, now)
	})
	if err != nil {
		return nil, Principal{}, err
	}
	value, err := s.seal(sessionEnvelope{SessionID: sessionID.String(), IdentityID: identityID.String(), ExpiresAt: expires})
	if err != nil {
		return nil, Principal{}, err
	}
	return secureCookie(SessionCookieName, value, expires), Principal{IdentityID: identityID, SessionID: sessionID, Subject: subject, Issuer: LocalIssuer, ExpiresAt: expires}, nil
}

func (s *Service) withAuthentication(ctx context.Context, change func(*postgres.Tx, postgres.AuthenticationStore) error) error {
	return postgres.Within(ctx, s.backend, pgx.ReadCommitted, func(tx *postgres.Tx) error {
		return change(tx, tx.AuthenticationStore())
	})
}

func (s *Service) seal(value any) (string, error) {
	plaintext, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := io.ReadFull(s.random, nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(append(nonce, s.aead.Seal(nil, nonce, plaintext, nil)...)), nil
}

func (s *Service) open(value string, target any) error {
	sealed, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(sealed) <= s.aead.NonceSize() {
		return ErrUnauthenticated
	}
	nonce := sealed[:s.aead.NonceSize()]
	plaintext, err := s.aead.Open(nil, nonce, sealed[s.aead.NonceSize():], nil)
	if err != nil {
		return ErrUnauthenticated
	}
	return json.Unmarshal(plaintext, target)
}

func secureCookie(name, value string, expires time.Time) *http.Cookie {
	return &http.Cookie{Name: name, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, Expires: expires, MaxAge: int(time.Until(expires).Seconds())}
}

func ClearCookie(name string) *http.Cookie {
	return &http.Cookie{Name: name, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1, Expires: time.Unix(1, 0)}
}
