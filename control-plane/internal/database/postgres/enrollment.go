package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	enrollmentstore "github.com/GentleKingson/ocservia/control-plane/internal/enrollment/store"
	"github.com/google/uuid"
)

type EnrollmentStore struct{ store }

func (t *Tx) EnrollmentStore() EnrollmentStore { return EnrollmentStore{t.store} }

func (s EnrollmentStore) WorkspaceExists(ctx context.Context, id uuid.UUID) (v bool, err error) {
	err = s.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM workspaces WHERE id=$1)`, id).Scan(&v)
	return
}

func (s EnrollmentStore) InsertToken(ctx context.Context, v enrollmentstore.Token) error {
	_, err := s.Exec(ctx, `INSERT INTO node_bootstrap_tokens(id,workspace_id,token_hash,expected_environment,expected_node_name,expires_at,created_by,created_at,expected_endpoint_id)VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, v.ID, v.WorkspaceID, v.Hash, v.Environment, v.ExpectedName, v.ExpiresAt, v.CreatedBy, v.CreatedAt, v.ExpectedEndpoint)
	return err
}

func (s EnrollmentStore) TokenByHash(ctx context.Context, hash []byte, lock bool) (v enrollmentstore.Token, err error) {
	q := `SELECT id,workspace_id,expected_environment,expected_node_name,bound_endpoint_id,expires_at,consumed_at,consumed_node_id,created_at,expected_endpoint_id FROM node_bootstrap_tokens WHERE token_hash=$1`
	if lock {
		q += " FOR UPDATE"
	}
	err = s.QueryRow(ctx, q, hash).Scan(&v.ID, &v.WorkspaceID, &v.Environment, &v.ExpectedName, &v.Endpoint, &v.ExpiresAt, &v.ConsumedAt, &v.ConsumedNode, &v.CreatedAt, &v.ExpectedEndpoint)
	return
}

func (s EnrollmentStore) ConsumeToken(ctx context.Context, token, node uuid.UUID, endpoint []byte, at time.Time) (bool, error) {
	n, err := s.Exec(ctx, `UPDATE node_bootstrap_tokens SET bound_endpoint_id=$1,consumed_node_id=$2,consumed_at=$3 WHERE id=$4 AND consumed_at IS NULL`, endpoint, node, at, token)
	return n == 1, err
}

func enrollmentNodeLock(lock enrollmentstore.Lock) string {
	switch lock {
	case enrollmentstore.ForUpdate:
		return " FOR UPDATE OF n,k"
	case enrollmentstore.ForShare:
		return " FOR SHARE OF n,k"
	default:
		return ""
	}
}

const enrollmentNodeColumns = `SELECT n.id,n.workspace_id,n.name,n.status,k.state,k.endpoint_id,n.authorization_revision,n.version FROM nodes n JOIN node_endpoint_keys k ON k.node_id=n.id `

func scanEnrollmentNode(row Row) (v enrollmentstore.Node, err error) {
	err = row.Scan(&v.ID, &v.WorkspaceID, &v.Name, &v.Status, &v.EndpointState, &v.Endpoint, &v.AuthorizationRevision, &v.Version)
	return
}

func (s EnrollmentStore) NodeByEndpoint(ctx context.Context, endpoint []byte, workspace uuid.UUID, lock enrollmentstore.Lock) (enrollmentstore.Node, error) {
	var scope any
	if workspace != uuid.Nil {
		scope = workspace
	}
	return scanEnrollmentNode(s.QueryRow(ctx, enrollmentNodeColumns+`WHERE k.endpoint_id=$1 AND ($2::uuid IS NULL OR n.workspace_id=$2)`+enrollmentNodeLock(lock), endpoint, scope))
}

func (s EnrollmentStore) NodeByID(ctx context.Context, id uuid.UUID, lock enrollmentstore.Lock) (enrollmentstore.Node, error) {
	return scanEnrollmentNode(s.QueryRow(ctx, enrollmentNodeColumns+`WHERE n.id=$1`+enrollmentNodeLock(lock), id))
}

func (s EnrollmentStore) EndpointExists(ctx context.Context, endpoint []byte) (v bool, err error) {
	err = s.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM node_endpoint_keys WHERE endpoint_id=$1)`, endpoint).Scan(&v)
	return
}

func (s EnrollmentStore) LiveNameExists(ctx context.Context, workspace uuid.UUID, name string) (bool, error) {
	var exists bool
	err := s.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM nodes WHERE workspace_id=$1 AND name=$2 AND status <> 'revoked')`, workspace, name).Scan(&exists)
	return exists, err
}

func (s EnrollmentStore) InsertNode(ctx context.Context, id, workspace uuid.UUID, name string, at time.Time) (bool, error) {
	n, err := s.Exec(ctx, `INSERT INTO nodes(id,workspace_id,name,status,created_at,updated_at)VALUES($1,$2,$3,'pending',$4,$4) ON CONFLICT (workspace_id,name) WHERE status <> 'revoked' DO NOTHING`, id, workspace, name, at)
	return n == 1, err
}

func (s EnrollmentStore) InsertEndpoint(ctx context.Context, id uuid.UUID, endpoint []byte, at time.Time) error {
	_, err := s.Exec(ctx, `INSERT INTO node_endpoint_keys(node_id,endpoint_id,state,bound_at)VALUES($1,$2,'pending',$3)`, id, endpoint, at)
	return err
}

func (s EnrollmentStore) InsertSealingKey(ctx context.Context, id uuid.UUID, key enrollmentstore.SealingKey, at time.Time) error {
	_, err := s.Exec(ctx, `INSERT INTO node_sealing_keys(node_id,purpose,version,key_id,public_key_sha256,created_at)VALUES($1,$2,$3,$4,$5,$6)`, id, key.Purpose, key.Version, key.ID, key.Digest, at)
	return err
}

func (s EnrollmentStore) SealingKeys(ctx context.Context, id uuid.UUID) ([]enrollmentstore.SealingKey, error) {
	return collectRows(ctx, s.store, `SELECT purpose,version,key_id,public_key_sha256 FROM node_sealing_keys WHERE node_id=$1 ORDER BY purpose`, func(r Rows) (key enrollmentstore.SealingKey, err error) {
		err = r.Scan(&key.Purpose, &key.Version, &key.ID, &key.Digest)
		return
	}, id)
}

func (s EnrollmentStore) Capabilities(ctx context.Context, id uuid.UUID, approved bool) ([]string, error) {
	return collectColumn[string](ctx, s.store, `SELECT capability FROM node_capabilities WHERE node_id=$1 AND (NOT $2::boolean OR approved) ORDER BY capability`, id, approved)
}

func (s EnrollmentStore) InsertCapabilities(ctx context.Context, id uuid.UUID, capabilities, unapproved []string) error {
	_, err := s.Exec(ctx, `INSERT INTO node_capabilities(node_id,capability,approved)
		SELECT $1, capability, capability <> ALL($3::text[]) FROM unnest($2::text[]) AS capability`, id, capabilities, unapproved)
	return err
}

func (s EnrollmentStore) Activate(ctx context.Context, id uuid.UUID, labels, policy string, at time.Time) (revision uint64, err error) {
	err = s.QueryRow(ctx, `UPDATE nodes SET status='active',labels=$2::jsonb,policy=$3,version=version+1,authorization_revision=authorization_revision+1,updated_at=$4 WHERE id=$1 RETURNING authorization_revision`, id, labels, policy, at).Scan(&revision)
	if err == nil {
		_, err = s.Exec(ctx, `UPDATE node_endpoint_keys SET state='active' WHERE node_id=$1`, id)
	}
	return
}

func (s EnrollmentStore) Revoke(ctx context.Context, id uuid.UUID, at time.Time) (revision uint64, err error) {
	err = s.QueryRow(ctx, `UPDATE nodes SET status='revoked',version=version+1,authorization_revision=authorization_revision+1,updated_at=$2 WHERE id=$1 RETURNING authorization_revision`, id, at).Scan(&revision)
	if err == nil {
		_, err = s.Exec(ctx, `UPDATE node_endpoint_keys SET state='revoked',revoked_at=$2 WHERE node_id=$1`, id, at)
	}
	return
}

func (s EnrollmentStore) EndpointPermitted(ctx context.Context, endpoint []byte, enroll bool) (v bool, err error) {
	q := `SELECT EXISTS(SELECT 1 FROM nodes n JOIN node_endpoint_keys k ON k.node_id=n.id WHERE k.endpoint_id=$1 AND n.status IN ('active','offline') AND k.state='active')`
	if enroll {
		q = `SELECT NOT EXISTS(SELECT 1 FROM node_endpoint_keys WHERE endpoint_id=$1 AND state='revoked')`
	}
	err = s.QueryRow(ctx, q, endpoint).Scan(&v)
	return
}

func (s EnrollmentStore) TrustSnapshot(ctx context.Context) ([]enrollmentstore.Node, error) {
	return collectRows(ctx, s.store, `SELECT n.id,k.endpoint_id,CASE WHEN n.status='revoked' OR k.state='revoked' THEN 'revoked' ELSE 'active' END,n.authorization_revision FROM nodes n JOIN node_endpoint_keys k ON k.node_id=n.id WHERE (n.status IN ('active','offline') AND k.state='active') OR k.state='revoked' ORDER BY n.id`, func(r Rows) (n enrollmentstore.Node, err error) {
		err = r.Scan(&n.ID, &n.Endpoint, &n.Status, &n.AuthorizationRevision)
		return
	})
}

type AttestationKey struct {
	NodeID                uuid.UUID
	KeyID                 string
	PublicKey             []byte
	CreatedAt, ApprovedAt time.Time
	ActivatedAt           time.Time
	ValidUntil            *time.Time
	PredecessorKeyID      *string
}

type AttestationVerificationKey struct {
	PublicKey   []byte
	State       string
	ActivatedAt time.Time
	ValidUntil  *time.Time // NULL means unlimited validity.
}

type PrivdAttestationStore struct{ tx *Tx }

func (t *Tx) PrivdAttestationStore() PrivdAttestationStore { return PrivdAttestationStore{t} }

func (s PrivdAttestationStore) KeyStateCounts(ctx context.Context) (map[string]int64, error) {
	counts := make(map[string]int64)
	err := walkRows(ctx, s.tx.store, `SELECT state,count(*) FROM node_privd_attestation_keys GROUP BY state`, func(r Rows) error {
		var state string
		var total int64
		if err := r.Scan(&state, &total); err != nil {
			return err
		}
		counts[state] = total
		return nil
	})
	if err != nil {
		return nil, err
	}
	return counts, nil
}

func (s PrivdAttestationStore) VerificationKey(ctx context.Context, node uuid.UUID, id string) (AttestationVerificationKey, error) {
	var k AttestationVerificationKey
	err := s.tx.QueryRow(ctx, `SELECT public_key,state,activated_at,valid_until FROM node_privd_attestation_keys WHERE node_id=$1 AND key_id=$2`, node, id).Scan(&k.PublicKey, &k.State, &k.ActivatedAt, &k.ValidUntil)
	return k, err
}

func (s PrivdAttestationStore) InsertKey(ctx context.Context, k AttestationKey) error {
	_, err := s.tx.Exec(ctx, `INSERT INTO node_privd_attestation_keys(node_id,key_id,algorithm,public_key,state,created_at,approved_at,activated_at,predecessor_key_id) VALUES($1,$2,'ed25519',$3,'active',$4,$4,$4,$5)`,
		k.NodeID, k.KeyID, k.PublicKey, k.CreatedAt, k.PredecessorKeyID)
	return err
}

func (s PrivdAttestationStore) ApproveCapability(ctx context.Context, node uuid.UUID, capability string) error {
	_, err := s.tx.Exec(ctx, `INSERT INTO node_capabilities(node_id,capability,approved) VALUES($1,$2,true) ON CONFLICT(node_id,capability) DO UPDATE SET approved=true`, node, capability)
	return err
}

func (s PrivdAttestationStore) BumpNodeRevision(ctx context.Context, node uuid.UUID, now time.Time) error {
	_, err := s.tx.Exec(ctx, `UPDATE nodes SET authorization_revision=authorization_revision+1,version=version+1,updated_at=$2 WHERE id=$1`, node, now)
	return err
}

func (s PrivdAttestationStore) FirstKey(ctx context.Context, node uuid.UUID) (string, AttestationVerificationKey, error) {
	var id string
	var k AttestationVerificationKey
	err := s.tx.QueryRow(ctx, `SELECT key_id,public_key,state,activated_at,valid_until FROM node_privd_attestation_keys WHERE node_id=$1 ORDER BY created_at,key_id LIMIT 1`, node).Scan(&id, &k.PublicKey, &k.State, &k.ActivatedAt, &k.ValidUntil)
	return id, k, err
}

type TrustConvergenceStore struct{ store }

func (t *Tx) TrustConvergenceStore() TrustConvergenceStore {
	return TrustConvergenceStore{t.store}
}

func (s TrustConvergenceStore) Enqueue(ctx context.Context, v enrollmentstore.TrustJob, at time.Time) error {
	_, err := s.Exec(ctx, `INSERT INTO node_trust_convergence
		(node_id,endpoint_id,desired_state,revision,reason,close_required,available_at,created_at,updated_at)
		VALUES($1,$2,$3,$4,$5,$3::text='revoked',$6,$6,$6)
		ON CONFLICT(node_id) DO UPDATE SET endpoint_id=EXCLUDED.endpoint_id,desired_state=EXCLUDED.desired_state,
		revision=EXCLUDED.revision,reason=EXCLUDED.reason,update_applied=false,close_required=EXCLUDED.close_required,
		close_applied=false,available_at=EXCLUDED.available_at,locked_by=NULL,locked_until=NULL,last_error=NULL,updated_at=EXCLUDED.updated_at
		WHERE node_trust_convergence.revision < EXCLUDED.revision`, v.NodeID, v.EndpointID, v.DesiredState, v.Revision, v.Reason, at)
	return err
}

func (s TrustConvergenceStore) Claim(ctx context.Context, worker uuid.UUID) (v enrollmentstore.TrustJob, err error) {
	at, err := wallTime(ctx, s.store)
	if err != nil {
		return v, err
	}
	err = s.QueryRow(ctx, `SELECT node_id,endpoint_id,desired_state,revision,reason,update_applied,close_required,close_applied,attempts
		FROM node_trust_convergence WHERE (NOT update_applied OR (close_required AND NOT close_applied))
		AND available_at<=$1 AND (locked_until IS NULL OR locked_until<=$1)
		ORDER BY available_at,node_id FOR UPDATE SKIP LOCKED LIMIT 1`, at).Scan(
		&v.NodeID, &v.EndpointID, &v.DesiredState, &v.Revision, &v.Reason, &v.UpdateApplied, &v.CloseRequired, &v.CloseApplied, &v.Attempts)
	if err != nil {
		return v, err
	}
	at, err = wallTime(ctx, s.store)
	if err != nil {
		return v, err
	}
	until := at.Add(enrollmentstore.TrustLeaseTTL)
	n, err := s.Exec(ctx, `UPDATE node_trust_convergence SET locked_by=$2,locked_until=$4,attempts=attempts+1,updated_at=$5 WHERE node_id=$1 AND revision=$3`, v.NodeID, worker, v.Revision, until, at)
	if err == nil && n != 1 {
		err = database.ErrNotFound
	}
	v.Attempts++
	return v, err
}

// Check time after the row lock, including waits that cross the lease deadline.
func (s TrustConvergenceStore) lockClaim(ctx context.Context, v enrollmentstore.TrustJob, worker uuid.UUID) (time.Time, bool, error) {
	var until *time.Time
	err := s.QueryRow(ctx, `SELECT locked_until FROM node_trust_convergence WHERE node_id=$1 AND revision=$2 AND locked_by=$3 AND attempts=$4 FOR UPDATE`, v.NodeID, v.Revision, worker, v.Attempts).Scan(&until)
	if errors.Is(err, database.ErrNotFound) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	at, err := wallTime(ctx, s.store)
	return at, err == nil && until != nil && until.After(at), err
}

func (s TrustConvergenceStore) Renew(ctx context.Context, v enrollmentstore.TrustJob, worker uuid.UUID) (bool, error) {
	at, valid, err := s.lockClaim(ctx, v, worker)
	if err != nil || !valid {
		return false, err
	}
	until := at.Add(enrollmentstore.TrustLeaseTTL)
	_, err = s.Exec(ctx, `UPDATE node_trust_convergence SET locked_until=$2,updated_at=$3 WHERE node_id=$1`, v.NodeID, until, at)
	return err == nil, err
}

func (s TrustConvergenceStore) MarkUpdateApplied(ctx context.Context, v enrollmentstore.TrustJob, worker uuid.UUID) (bool, error) {
	at, valid, err := s.lockClaim(ctx, v, worker)
	if err != nil || !valid {
		return false, err
	}
	until := at.Add(enrollmentstore.TrustLeaseTTL)
	_, err = s.Exec(ctx, `UPDATE node_trust_convergence SET update_applied=true,locked_until=$2,last_error=NULL,updated_at=$3 WHERE node_id=$1`, v.NodeID, until, at)
	return err == nil, err
}

func (s TrustConvergenceStore) MarkCloseApplied(ctx context.Context, v enrollmentstore.TrustJob, worker uuid.UUID) (bool, error) {
	at, valid, err := s.lockClaim(ctx, v, worker)
	if err != nil || !valid {
		return false, err
	}
	n, err := s.Exec(ctx, `UPDATE node_trust_convergence SET close_applied=true,locked_by=NULL,locked_until=NULL,last_error=NULL,updated_at=$2 WHERE node_id=$1 AND update_applied AND close_required`, v.NodeID, at)
	return n == 1, err
}

func (s TrustConvergenceStore) UnlockComplete(ctx context.Context, v enrollmentstore.TrustJob, worker uuid.UUID) error {
	at, valid, err := s.lockClaim(ctx, v, worker)
	if err != nil || !valid {
		return err
	}
	_, err = s.Exec(ctx, `UPDATE node_trust_convergence SET locked_by=NULL,locked_until=NULL,last_error=NULL,updated_at=$2 WHERE node_id=$1 AND update_applied AND (NOT close_required OR close_applied)`, v.NodeID, at)
	return err
}

func (s TrustConvergenceStore) Release(ctx context.Context, v enrollmentstore.TrustJob, worker uuid.UUID, delay time.Duration, detail string) error {
	at, valid, err := s.lockClaim(ctx, v, worker)
	if err != nil || !valid {
		return err
	}
	next := at.Add(delay)
	_, err = s.Exec(ctx, `UPDATE node_trust_convergence SET locked_by=NULL,locked_until=NULL,available_at=$2,last_error=$3,updated_at=$4 WHERE node_id=$1`, v.NodeID, next, detail, at)
	return err
}

func (s TrustConvergenceStore) RecordSynchronized(ctx context.Context, v enrollmentstore.TrustJob, closed bool) (bool, error) {
	at, err := wallTime(ctx, s.store)
	if err != nil {
		return false, err
	}
	n, err := s.Exec(ctx, `UPDATE node_trust_convergence SET update_applied=true,close_applied=close_applied OR (close_required AND $6),last_error=NULL,updated_at=$7
		WHERE node_id=$1 AND endpoint_id=$2 AND desired_state=$3 AND revision=$4 AND reason=$5`, v.NodeID, v.EndpointID, v.DesiredState, v.Revision, v.Reason, closed, at)
	return n == 1, err
}
