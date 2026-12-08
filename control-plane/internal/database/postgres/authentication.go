package postgres

import (
	"context"
	"time"

	"github.com/GentleKingson/ocservia/control-plane/internal/authstore"
	"github.com/google/uuid"
)

type AuthenticationStore struct{ tx *Tx }

const bootstrapIdentity = ` FROM local_auth_bootstrap b JOIN identities i ON i.id=b.identity_id AND i.issuer='local' `
const bootstrapCredential = bootstrapIdentity + `JOIN local_credentials c ON c.identity_id=i.id AND c.username=i.subject `

func (s AuthenticationStore) LockManagement(ctx context.Context) error {
	_, err := s.tx.Exec(ctx, `SELECT pg_advisory_xact_lock(734821032)`)
	return err
}
func (s AuthenticationStore) LockOnlyWorkspace(ctx context.Context, id uuid.UUID) error {
	return s.tx.QueryRow(ctx, `SELECT id FROM workspaces WHERE id=$1 AND NOT EXISTS (SELECT 1 FROM workspaces WHERE id<>$1) FOR KEY SHARE`, id).Scan(&id)
}
func (s AuthenticationStore) NodeWorkspace(ctx context.Context, id uuid.UUID) (uuid.UUID, error) {
	var workspace uuid.UUID
	err := s.tx.QueryRow(ctx, `SELECT workspace_id FROM nodes WHERE id=$1`, id).Scan(&workspace)
	return workspace, err
}
func (s AuthenticationStore) OperationWorkspace(ctx context.Context, id uuid.UUID) (uuid.UUID, error) {
	var workspace uuid.UUID
	err := s.tx.QueryRow(ctx, `SELECT workspace_id FROM operations WHERE id=$1`, id).Scan(&workspace)
	return workspace, err
}
func (s AuthenticationStore) Initialized(ctx context.Context) (bool, error) {
	var yes bool
	err := s.tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM local_auth_bootstrap)`).Scan(&yes)
	return yes, err
}
func (s AuthenticationStore) InsertBootstrap(ctx context.Context, id, workspace uuid.UUID, now time.Time) error {
	_, err := s.tx.Exec(ctx, `INSERT INTO local_auth_bootstrap(singleton,identity_id,workspace_id,created_at) VALUES(true,$1,$2,$3)`, id, workspace, now)
	return err
}
func (s AuthenticationStore) DeleteIdentityAttempts(ctx context.Context, id uuid.UUID) error {
	_, err := s.tx.Exec(ctx, `DELETE FROM local_auth_attempts WHERE username IN ((SELECT username FROM local_credentials WHERE identity_id=$1),$2)`, id, authstore.PasswordChangeAttemptKey(id))
	return err
}

// DevelopmentWorkspace preserves the simulator's unbound workspace without
// letting the development principal choose one when the database is ambiguous.
func (s AuthenticationStore) DevelopmentWorkspace(ctx context.Context) (w authstore.Workspace, err error) {
	err = s.tx.QueryRow(ctx, `SELECT id,name,slug,version FROM workspaces WHERE id=(SELECT id FROM workspaces LIMIT 2)`).Scan(&w.ID, &w.Name, &w.Slug, &w.Version)
	return
}
func (s AuthenticationStore) WorkspaceExists(ctx context.Context, id uuid.UUID) error {
	return s.tx.QueryRow(ctx, `SELECT id FROM workspaces WHERE id=$1`, id).Scan(&id)
}
func (s AuthenticationStore) ActiveLocalUsername(ctx context.Context, id uuid.UUID) (string, error) {
	var username string
	err := s.tx.QueryRow(ctx, `SELECT c.username`+bootstrapCredential+`WHERE i.id=$1 AND i.disabled_at IS NULL`, id).Scan(&username)
	return username, err
}

const activeSession = `s.revoked_at IS NULL AND s.expires_at>clock_timestamp() AND NOT s.break_glass`

func (s AuthenticationStore) LockActiveSession(ctx context.Context, identity, session uuid.UUID) (uuid.UUID, error) {
	// Lock identity before session, matching the reset path's lock order.
	var workspace uuid.UUID
	if err := s.tx.QueryRow(ctx, `SELECT b.workspace_id`+bootstrapIdentity+`WHERE i.id=$1 AND i.disabled_at IS NULL FOR SHARE OF i`, identity).Scan(&workspace); err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err := s.tx.QueryRow(ctx, `SELECT id FROM auth_sessions s WHERE id=$1 AND identity_id=$2 AND `+activeSession+` FOR SHARE`, session, identity).Scan(&id)
	return workspace, err
}
func (s AuthenticationStore) LockPassword(ctx context.Context, id uuid.UUID, username, hash string) error {
	return s.tx.QueryRow(ctx, `SELECT identity_id FROM local_credentials WHERE identity_id=$1 AND username=$2 AND password_hash=$3 FOR UPDATE`, id, username, hash).Scan(&id)
}
func (s AuthenticationStore) LockBootstrapAdmin(ctx context.Context) (identity, workspace uuid.UUID, username string, err error) {
	err = s.tx.QueryRow(ctx, `SELECT i.id, b.workspace_id, c.username`+bootstrapCredential+
		`WHERE i.disabled_at IS NULL FOR UPDATE OF i,c`).Scan(&identity, &workspace, &username)
	return
}
func (s AuthenticationStore) SetPassword(ctx context.Context, id uuid.UUID, hash string, now time.Time) error {
	_, err := s.tx.Exec(ctx, `UPDATE local_credentials SET password_hash=$2,password_changed_at=$3,updated_at=$3 WHERE identity_id=$1`, id, hash, now)
	return err
}
func (s AuthenticationStore) RevokeIdentitySessions(ctx context.Context, id uuid.UUID, now time.Time) error {
	_, err := s.tx.Exec(ctx, `UPDATE auth_sessions SET revoked_at=$2 WHERE identity_id=$1 AND revoked_at IS NULL`, id, now)
	return err
}
func (t *Tx) AuthenticationStore() AuthenticationStore { return AuthenticationStore{t} }
func (b *Backend) ReadLocalCredential(ctx context.Context, username string) (authstore.Credential, error) {
	var c authstore.Credential
	err := b.QueryRow(ctx, `SELECT i.id,c.password_hash,i.disabled_at IS NOT NULL`+bootstrapCredential+`WHERE c.username=$1`, username).Scan(&c.ID, &c.Hash, &c.Disabled)
	return c, err
}
func (s AuthenticationStore) InsertCredential(ctx context.Context, id uuid.UUID, username, hash string, now time.Time) error {
	if _, err := s.tx.Exec(ctx, `INSERT INTO identities(id,issuer,subject,created_at,updated_at) VALUES($1,'local',$2,$3,$3)`, id, username, now); err != nil {
		return err
	}
	_, err := s.tx.Exec(ctx, `INSERT INTO local_credentials(identity_id,username,password_hash,created_at,updated_at,password_changed_at) VALUES($1,$2,$3,$4,$4,$4)`, id, username, hash, now)
	return err
}
func (s AuthenticationStore) LockCredential(ctx context.Context, id uuid.UUID, username, hash string) error {
	return s.tx.QueryRow(ctx, `SELECT i.id`+bootstrapCredential+
		`WHERE i.id=$1 AND c.username=$2 AND c.password_hash=$3 AND i.disabled_at IS NULL FOR UPDATE OF i,c`, id, username, hash).Scan(&id)
}
func (s AuthenticationStore) InsertSession(ctx context.Context, id, identity uuid.UUID, expires, now time.Time) error {
	_, err := s.tx.Exec(ctx, `INSERT INTO auth_sessions(id,identity_id,expires_at,created_at) VALUES($1,$2,$3,$4)`, id, identity, expires, now)
	return err
}
func (s AuthenticationStore) Session(ctx context.Context, id, identity uuid.UUID) (authstore.Session, error) {
	var session authstore.Session
	w := &session.Workspace
	err := s.tx.QueryRow(ctx, `SELECT i.subject,s.expires_at,w.id,w.name,w.slug,w.version`+bootstrapIdentity+
		`JOIN auth_sessions s ON s.identity_id=i.id JOIN workspaces w ON w.id=b.workspace_id
		WHERE s.id=$1 AND i.id=$2 AND i.disabled_at IS NULL AND `+activeSession, id, identity).
		Scan(&session.Subject, &session.ExpiresAt, &w.ID, &w.Name, &w.Slug, &w.Version)
	return session, err
}
func (s AuthenticationStore) RevokeSession(ctx context.Context, id, identity uuid.UUID) error {
	_, err := s.tx.Exec(ctx, `UPDATE auth_sessions SET revoked_at=now() WHERE id=$1 AND identity_id=$2 AND revoked_at IS NULL`, id, identity)
	return err
}
func (s AuthenticationStore) ReserveAttempt(ctx context.Context, username string, lease uuid.UUID, capacity int, window, duration time.Duration) (bool, error) {
	if _, err := s.tx.Exec(ctx, `SELECT pg_advisory_xact_lock(734821033)`); err != nil {
		return false, err
	}
	if _, err := s.tx.Exec(ctx, `DELETE FROM local_auth_attempts WHERE expires_at<=statement_timestamp()`); err != nil {
		return false, err
	}
	var exists bool
	if err := s.tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM local_auth_attempts WHERE username=$1)`, username).Scan(&exists); err != nil {
		return false, err
	}
	if !exists {
		var count int
		if err := s.tx.QueryRow(ctx, `SELECT count(*) FROM local_auth_attempts`).Scan(&count); err != nil {
			return false, err
		}
		if count >= capacity {
			return false, authstore.ErrAttemptCapacity
		}
		if _, err := s.tx.Exec(ctx, `INSERT INTO local_auth_attempts(username,window_until,expires_at) VALUES($1,clock_timestamp()+$2::interval,clock_timestamp()+$2::interval)`, username, window.String()); err != nil {
			return false, err
		}
	}
	n, err := s.tx.Exec(ctx, `UPDATE local_auth_attempts SET failures=CASE WHEN window_until<=clock_timestamp() THEN 0 ELSE failures END,window_until=CASE WHEN window_until<=clock_timestamp() THEN clock_timestamp()+$3::interval ELSE window_until END,lease_id=$2,lease_until=clock_timestamp()+$4::interval,expires_at=GREATEST(CASE WHEN window_until<=clock_timestamp() THEN clock_timestamp()+$3::interval ELSE window_until END,clock_timestamp()+$4::interval) WHERE username=$1 AND blocked_until<=clock_timestamp() AND lease_until<=clock_timestamp()`, username, lease, window.String(), duration.String())
	return n == 1, err
}
func (s AuthenticationStore) FinishAttempt(ctx context.Context, username string, lease uuid.UUID, failed bool) error {
	_, err := s.tx.Exec(ctx, `UPDATE local_auth_attempts SET failures=CASE WHEN $3 THEN LEAST(failures+1,14) ELSE failures END,blocked_until=CASE WHEN $3 AND failures>=4 THEN clock_timestamp()+LEAST(300,power(2,LEAST(failures-4,9))) * interval '1 second' ELSE blocked_until END,expires_at=GREATEST(window_until,CASE WHEN $3 AND failures>=4 THEN clock_timestamp()+LEAST(300,power(2,LEAST(failures-4,9))) * interval '1 second' ELSE blocked_until END),lease_id=NULL,lease_until='-infinity' WHERE username=$1 AND lease_id=$2 AND lease_until>clock_timestamp()`, username, lease, failed)
	return err
}
func (s AuthenticationStore) ClearAttempt(ctx context.Context, username string, lease uuid.UUID) (bool, error) {
	n, err := s.tx.Exec(ctx, `DELETE FROM local_auth_attempts WHERE username=$1 AND lease_id=$2 AND lease_until>clock_timestamp()`, username, lease)
	return n == 1, err
}
