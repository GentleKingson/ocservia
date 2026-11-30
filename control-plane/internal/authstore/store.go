// Package authstore owns the storage contract shared by authentication and single-admin workspace authorization.
package authstore

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

var ErrAttemptCapacity = errors.New("Local authentication attempt capacity exhausted")

// PasswordChangeAttemptKey keys an authenticated password change's attempt
// state apart from anonymous login. The colon is outside the Local username
// alphabet, so no login name can collide with this namespace.
func PasswordChangeAttemptKey(identity uuid.UUID) string {
	return "password-change:" + identity.String()
}

type Credential struct {
	ID       uuid.UUID
	Hash     string
	Disabled bool
}

type Session struct {
	Issuer, Subject string
	BreakGlass      bool
	ExpiresAt       time.Time
}

type Workspace struct {
	ID      uuid.UUID `json:"id"`
	Name    string    `json:"name"`
	Slug    string    `json:"slug"`
	Version int64     `json:"version"`
}
