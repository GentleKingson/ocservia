package postgres

import (
	"context"
	"time"

	"github.com/GentleKingson/ocservia/control-plane/internal/authstore"
	"github.com/google/uuid"
)

type AuthenticationStore struct{ tx *Tx }

func (b *Backend) HasLocalCredential(ctx context.Context, id uuid.UUID) (bool, error) {
	var found bool
	err := b.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM identities i JOIN local_credentials c ON c.identity_id=i.id WHERE i.id=$1 AND i.issuer='local' AND i.subject=c.username)`, id).Scan(&found)
	return found, err
}

func (s AuthenticationStore) LockManagement(ctx context.Context) error {
	_, err := s.tx.Exec(ctx, `SELECT pg_advisory_xact_lock(734821032)`)
	return err
}
func (s AuthenticationStore) WorkspaceExists(ctx context.Context, id uuid.UUID) error {
	return s.tx.QueryRow(ctx, `SELECT id FROM workspaces WHERE id=$1 FOR KEY SHARE`, id).Scan(&id)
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
	err := s.tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM local_auth_bootstrap) OR EXISTS(SELECT 1 FROM identities i JOIN workspace_admins a ON a.identity_id=i.id WHERE i.issuer='local')`).Scan(&yes)
	return yes, err
}
func (s AuthenticationStore) BindWorkspaceAdmin(ctx context.Context, workspace, identity uuid.UUID, now time.Time) error {
	_, err := s.tx.Exec(ctx, `INSERT INTO workspace_admins(workspace_id,identity_id,created_at) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, workspace, identity, now)
	return err
}
func (s AuthenticationStore) IsWorkspaceAdmin(ctx context.Context, workspace, identity uuid.UUID) (bool, error) {
	var yes bool
	err := s.tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM workspace_admins WHERE workspace_id=$1 AND identity_id=$2)`, workspace, identity).Scan(&yes)
	return yes, err
}
func (s AuthenticationStore) IsWorkspaceAdminOrBreakGlass(ctx context.Context, workspace, identity, session uuid.UUID) (bool, error) {
	var yes bool
	err := s.tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM workspace_admins WHERE workspace_id=$1 AND identity_id=$2) OR EXISTS(SELECT 1 FROM auth_sessions WHERE id=$3 AND break_glass)`, workspace, identity, session).Scan(&yes)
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
func (s AuthenticationStore) BreakGlassUsed(ctx context.Context, fingerprint []byte) (bool, error) {
	var used bool
	err := s.tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM break_glass_uses WHERE credential_fingerprint=$1 AND rotation_required=true)`, fingerprint).Scan(&used)
	return used, err
}
func (s AuthenticationStore) BreakGlassIdentity(ctx context.Context, id uuid.UUID, now time.Time) (uuid.UUID, error) {
	err := s.tx.QueryRow(ctx, `INSERT INTO identities(id,issuer,subject,display_name,created_at,updated_at) VALUES($1,'break-glass','offline','Break-glass',$2,$2) ON CONFLICT(issuer,subject) DO UPDATE SET updated_at=EXCLUDED.updated_at RETURNING id`, id, now).Scan(&id)
	return id, err
}
func (s AuthenticationStore) RecordBreakGlass(ctx context.Context, fingerprint []byte, id, session, alert uuid.UUID, now time.Time) error {
	if _, err := s.tx.Exec(ctx, `INSERT INTO break_glass_uses(credential_fingerprint,identity_id,used_at,source_session_id,rotation_required) VALUES($1,$2,$3,$4,true)`, fingerprint, id, now, session); err != nil {
		return err
	}
	_, err := s.tx.Exec(ctx, `INSERT INTO security_alerts(id,severity,kind,source_session_id,created_at) VALUES($1,'critical','break_glass.used',$2,$3)`, alert, session, now)
	return err
}
func (s AuthenticationStore) Workspaces(ctx context.Context) ([]uuid.UUID, error) {
	return collectColumn[uuid.UUID](ctx, s.tx.store, `SELECT id FROM workspaces ORDER BY id`)
}

const visibleWorkspace = `($2 OR EXISTS (SELECT 1 FROM workspace_admins a WHERE a.workspace_id=w.id AND a.identity_id=$1))`

func (s AuthenticationStore) AuthorizedWorkspaces(ctx context.Context, identity uuid.UUID, breakGlass bool) ([]authstore.Workspace, error) {
	return collectRows(ctx, s.tx.store, `SELECT w.id,w.name,w.slug,w.version FROM workspaces w WHERE `+visibleWorkspace+` ORDER BY w.name,w.id`, func(r Rows) (w authstore.Workspace, err error) {
		err = r.Scan(&w.ID, &w.Name, &w.Slug, &w.Version)
		return
	}, identity, breakGlass)
}

func (s AuthenticationStore) AuthorizedWorkspaceIDs(ctx context.Context, identity uuid.UUID, breakGlass bool, requested uuid.UUID) ([]uuid.UUID, error) {
	return collectColumn[uuid.UUID](ctx, s.tx.store, `SELECT w.id FROM workspaces w WHERE `+visibleWorkspace+` AND ($3::uuid IS NULL OR w.id=$3) LIMIT 2`,
		identity, breakGlass, uuid.NullUUID{UUID: requested, Valid: requested != uuid.Nil})
}
func (s AuthenticationStore) ActiveLocalUsername(ctx context.Context, id uuid.UUID) (string, error) {
	var username string
	err := s.tx.QueryRow(ctx, `SELECT c.username FROM local_credentials c JOIN identities i ON i.id=c.identity_id WHERE i.id=$1 AND i.issuer='local' AND i.subject=c.username AND i.disabled_at IS NULL`, id).Scan(&username)
	return username, err
}
func (s AuthenticationStore) LockActiveSession(ctx context.Context, identity, session uuid.UUID, local bool) error {
	var id uuid.UUID
	if err := s.tx.QueryRow(ctx, `SELECT id FROM identities WHERE id=$1 AND disabled_at IS NULL AND (NOT $2 OR issuer='local') FOR SHARE`, identity, local).Scan(&id); err != nil {
		return err
	}
	return s.tx.QueryRow(ctx, `SELECT id FROM auth_sessions WHERE id=$1 AND identity_id=$2 AND revoked_at IS NULL AND expires_at>clock_timestamp() AND (NOT $3 OR NOT break_glass) FOR SHARE`, session, identity, local).Scan(&id)
}
func (s AuthenticationStore) LockPassword(ctx context.Context, id uuid.UUID, username, hash string) error {
	return s.tx.QueryRow(ctx, `SELECT identity_id FROM local_credentials WHERE identity_id=$1 AND username=$2 AND password_hash=$3 FOR UPDATE`, id, username, hash).Scan(&id)
}
func (s AuthenticationStore) ManagementWorkspace(ctx context.Context) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.tx.QueryRow(ctx, `SELECT workspace_id FROM local_auth_bootstrap WHERE singleton`).Scan(&id)
	return id, err
}
func (s AuthenticationStore) LockBootstrapAdmin(ctx context.Context) (identity, workspace uuid.UUID, username string, err error) {
	err = s.tx.QueryRow(ctx, `SELECT i.id, b.workspace_id, c.username
		FROM local_auth_bootstrap b
		JOIN identities i ON i.id=b.identity_id
		JOIN local_credentials c ON c.identity_id=i.id AND c.username=i.subject
		JOIN workspace_admins a ON a.workspace_id=b.workspace_id AND a.identity_id=i.id
		WHERE b.singleton AND i.issuer='local' AND i.disabled_at IS NULL
		FOR UPDATE OF i, c`).Scan(&identity, &workspace, &username)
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
	err := b.QueryRow(ctx, `SELECT i.id,c.password_hash,i.disabled_at IS NOT NULL FROM local_credentials c JOIN identities i ON i.id=c.identity_id WHERE c.username=$1 AND i.issuer='local' AND i.subject=c.username`, username).Scan(&c.ID, &c.Hash, &c.Disabled)
	return c, err
}
func (s AuthenticationStore) InsertCredential(ctx context.Context, id uuid.UUID, username, hash string, now time.Time) error {
	if _, err := s.tx.Exec(ctx, `INSERT INTO identities(id,issuer,subject,created_at,updated_at) VALUES($1,'local',$2,$3,$3)`, id, username, now); err != nil {
		return err
	}
	_, err := s.tx.Exec(ctx, `INSERT INTO local_credentials(identity_id,username,password_hash,created_at,updated_at,password_changed_at) VALUES($1,$2,$3,$4,$4,$4)`, id, username, hash, now)
	return err
}
func (s AuthenticationStore) LockCredential(ctx context.Context, id uuid.UUID, issuer, subject, hash string) (uuid.UUID, error) {
	err := s.tx.QueryRow(ctx, `SELECT i.id FROM identities i JOIN local_credentials c ON c.identity_id=i.id WHERE i.id=$1 AND i.issuer=$2 AND i.subject=$3 AND c.username=i.subject AND c.password_hash=$4 AND i.disabled_at IS NULL FOR UPDATE OF i,c`, id, issuer, subject, hash).Scan(&id)
	return id, err
}
func (s AuthenticationStore) InsertSession(ctx context.Context, id, identity uuid.UUID, expires time.Time, glass bool, now time.Time) error {
	_, err := s.tx.Exec(ctx, `INSERT INTO auth_sessions(id,identity_id,expires_at,break_glass,created_at) VALUES($1,$2,$3,$4,$5)`, id, identity, expires, glass, now)
	return err
}
func (s AuthenticationStore) Session(ctx context.Context, id, identity uuid.UUID) (authstore.Session, error) {
	var session authstore.Session
	err := s.tx.QueryRow(ctx, `SELECT i.issuer,i.subject,s.break_glass,s.expires_at FROM auth_sessions s JOIN identities i ON i.id=s.identity_id WHERE s.id=$1 AND s.identity_id=$2 AND s.revoked_at IS NULL AND s.expires_at>now() AND i.disabled_at IS NULL`, id, identity).Scan(&session.Issuer, &session.Subject, &session.BreakGlass, &session.ExpiresAt)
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
