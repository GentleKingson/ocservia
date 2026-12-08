package auth

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type mutationDB struct {
	postgres.Database
	tx *mutationAuthentication
}

func (b mutationDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return b.tx, nil }

type mutationAuthentication struct {
	pgx.Tx
	sessionErr        error
	identity, session uuid.UUID
	workspace         uuid.UUID
	retiredSession    bool
}

type mutationRow func([]any) error

func (r mutationRow) Scan(dest ...any) error { return r(dest) }

func (a *mutationAuthentication) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	return mutationRow(func(dest []any) error {
		switch {
		case strings.Contains(sql, "FROM local_auth_bootstrap") && args[0] == a.identity:
			*dest[0].(*uuid.UUID) = a.workspace
			return nil
		case strings.Contains(sql, "FROM auth_sessions") && args[0] == a.session && args[1] == a.identity:
			if a.retiredSession && strings.Contains(sql, "NOT s.break_glass") {
				return pgx.ErrNoRows
			}
			return a.sessionErr
		default:
			return pgx.ErrNoRows
		}
	})
}

func TestSingleAdminMutationAuthorization(t *testing.T) {
	identity, session, workspace := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for _, tc := range []struct {
		name           string
		sessionErr     error
		crossWorkspace bool
		retiredSession bool
		allowed        bool
	}{
		{name: "workspace-admin", allowed: true},
		{name: "retired-emergency-session", retiredSession: true},
		{name: "disabled-or-revoked-session", sessionErr: database.ErrNotFound},
		{name: "different-workspace", crossWorkspace: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			authStore := &mutationAuthentication{identity: identity, session: session, workspace: workspace, sessionErr: tc.sessionErr, retiredSession: tc.retiredSession}
			target := workspace
			if tc.crossWorkspace {
				target = uuid.Must(uuid.NewV7())
			}
			tx, err := postgres.Begin(t.Context(), mutationDB{tx: authStore}, database.ReadCommitted)
			if err != nil {
				t.Fatal(err)
			}
			err = AuthorizeMutationTx(t.Context(), tx, identity, session, target)
			if tc.allowed && err != nil {
				t.Fatal(err)
			}
			if !tc.allowed && !errors.Is(err, ErrForbidden) {
				t.Fatalf("expected denial, got %v", err)
			}
		})
	}
}
