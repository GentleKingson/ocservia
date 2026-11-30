// Package database defines classified Controller database errors and isolation levels.
package database

import "errors"

type Isolation uint8

const (
	DefaultIsolation Isolation = iota
	ReadCommitted
	RepeatableRead
	Serializable
)

var (
	ErrCommitUnknown = errors.New("database: commit outcome unknown")
	ErrNotFound      = errors.New("database: not found")
	ErrUnique        = errors.New("database: unique constraint")
	ErrForeignKey    = errors.New("database: foreign key constraint")
	ErrConstraint    = errors.New("database: constraint")
	ErrSerialization = errors.New("database: serialization failure")
	ErrDeadlock      = errors.New("database: deadlock")
	ErrPermission    = errors.New("database: permission denied")
	ErrTxClosed      = errors.New("database: transaction closed")
	ErrTxAborted     = errors.New("database: transaction aborted")
	ErrUnsupported   = errors.New("database: unsupported operation")
	// ErrUnavailable describes connection availability, not a known rollback
	// or permission to replay a transaction callback.
	ErrUnavailable = errors.New("database: connection unavailable")
)

type PoolStats struct {
	Acquired, Idle, Total int64
}
