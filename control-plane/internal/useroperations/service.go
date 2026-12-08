// Package useroperations manages user quota and expiry policies and their scheduler.
package useroperations

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/GentleKingson/ocservia/control-plane/internal/audit"
	"github.com/GentleKingson/ocservia/control-plane/internal/auth"
	"github.com/GentleKingson/ocservia/control-plane/internal/canonicalcbor"
	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
	tracecontext "github.com/GentleKingson/ocservia/control-plane/internal/platform/telemetry"
	userstore "github.com/GentleKingson/ocservia/control-plane/internal/useroperations/store"
	"github.com/GentleKingson/ocservia/control-plane/internal/userstate"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	DefaultGlobalConcurrency = 50
	MaxSafeQuotaBytes        = 1<<53 - 1
)

var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

var (
	ErrInvalidRequest      = errors.New("user operations request is invalid")
	ErrNotFound            = errors.New("user policy was not found")
	ErrVersionConflict     = errors.New("user policy version is stale")
	ErrIdempotencyConflict = errors.New("idempotency key was reused with different input")
	ErrLegacyCleanup       = errors.New("cleanup of an unfinished pre-atomic policy claim failed")
)

type Policy struct {
	NodeID          uuid.UUID  `json:"node_id"`
	Username        string     `json:"username"`
	QuotaPeriod     string     `json:"quota_period"`
	QuotaDirection  string     `json:"quota_direction"`
	QuotaBytes      int64      `json:"quota_bytes"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	Version         int64      `json:"version"`
	PeriodStart     time.Time  `json:"period_start"`
	ObservedRXBytes int64      `json:"observed_rx_bytes"`
	ObservedTXBytes int64      `json:"observed_tx_bytes"`
	ObservedAt      *time.Time `json:"observed_at,omitempty"`
	Exceeded        bool       `json:"exceeded"`
	Expired         bool       `json:"expired"`
	Convergence     string     `json:"convergence"`
}

type PolicyRequest struct {
	NodeID, ActorIdentityID, ActorSessionID uuid.UUID
	Username, QuotaPeriod, QuotaDirection   string
	QuotaBytes, ExpectedVersion             int64
	ExpiresAt                               *time.Time
	IdempotencyKey, ActorID, Reason         string
	RequestID, Traceparent                  string
}

type Service struct {
	backend   postgres.Database
	users     *userstate.Service
	now       func() time.Time
	newID     func() uuid.UUID
	batchSize int
}

func New(backend postgres.Database, users *userstate.Service) *Service {
	return &Service{backend: backend, users: users, now: func() time.Time { return time.Now().UTC() }, newID: func() uuid.UUID { return uuid.Must(uuid.NewV7()) }, batchSize: DefaultGlobalConcurrency}
}

func NewWithConcurrency(backend postgres.Database, users *userstate.Service, concurrency int) *Service {
	service := New(backend, users)
	if concurrency > 0 {
		service.batchSize = concurrency
	}
	return service
}

func (s *Service) SetPolicy(ctx context.Context, request PolicyRequest) (Policy, bool, error) {
	if err := validatePolicyRequest(request); err != nil {
		return Policy{}, false, err
	}
	request.Username = strings.TrimSpace(request.Username)
	digest := policyDigest(request)
	tx, err := postgres.Begin(ctx, s.backend, pgx.ReadCommitted)
	if err != nil {
		return Policy{}, false, err
	}
	defer tx.Cleanup()
	store := tx.UserOperationsStore()
	workspaceID, err := store.LockUser(ctx, request.NodeID, request.Username)
	if err != nil {
		if errors.Is(err, database.ErrNotFound) {
			return Policy{}, false, ErrNotFound
		}
		return Policy{}, false, err
	}
	if err := auth.AuthorizeMutationTx(ctx, tx, request.ActorIdentityID, request.ActorSessionID, workspaceID); err != nil {
		return Policy{}, false, err
	}
	receipt, err := store.Mutation(ctx, workspaceID, request.IdempotencyKey)
	if err == nil {
		if !digest.Matches(receipt.Hash) {
			return Policy{}, false, ErrIdempotencyConflict
		}
		policy, readErr := readPolicy(ctx, store, request.NodeID, request.Username, s.now())
		if readErr != nil {
			return Policy{}, false, readErr
		}
		if policy.Version < receipt.Version {
			return Policy{}, false, errors.New("replayed policy version is unavailable")
		}
		return policy, true, tx.Commit(ctx)
	}
	if !errors.Is(err, database.ErrNotFound) {
		return Policy{}, false, err
	}
	currentVersion, err := store.LockPolicy(ctx, request.NodeID, request.Username)
	if errors.Is(err, database.ErrNotFound) {
		currentVersion = 0
	} else if err != nil {
		return Policy{}, false, err
	}
	if currentVersion != request.ExpectedVersion {
		return Policy{}, false, ErrVersionConflict
	}
	now := s.now().UTC()
	nextVersion := currentVersion + 1
	err = store.PutPolicy(ctx, userstore.Policy{NodeID: request.NodeID, Username: request.Username, QuotaPeriod: request.QuotaPeriod, QuotaDirection: request.QuotaDirection, QuotaBytes: request.QuotaBytes, ExpiresAt: request.ExpiresAt, Version: nextVersion, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		return Policy{}, false, err
	}
	mutationID := s.newID()
	if err := store.InsertMutation(ctx, userstore.Mutation{ID: mutationID, WorkspaceID: workspaceID, NodeID: request.NodeID, Username: request.Username, IdempotencyKey: request.IdempotencyKey, Hash: digest[:], Version: nextVersion, At: now}); err != nil {
		return Policy{}, false, err
	}
	after, _ := json.Marshal(map[string]any{"quota_period": request.QuotaPeriod, "quota_direction": request.QuotaDirection, "quota_bytes": request.QuotaBytes, "expires_at": request.ExpiresAt, "version": nextVersion})
	if err := audit.AppendChainTx(ctx, tx, audit.ChainRecord{WorkspaceID: workspaceID, ActorType: "user", ActorID: request.ActorID, SessionID: optionalUUID(request.ActorSessionID), Action: "user.policy.set", ResourceType: "user_policy", ResourceID: mutationID, NodeID: &request.NodeID, RequestID: request.RequestID, TraceID: tracecontext.TraceID(request.Traceparent), Reason: request.Reason, AfterSummary: after, At: now}); err != nil {
		return Policy{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Policy{}, false, err
	}
	policy, err := s.GetPolicy(ctx, request.NodeID, request.Username)
	return policy, false, err
}

func (s *Service) GetPolicy(ctx context.Context, nodeID uuid.UUID, username string) (Policy, error) {
	var policy Policy
	err := s.withStore(ctx, func(store postgres.UserOperationsStore) (err error) {
		policy, err = readPolicy(ctx, store, nodeID, username, s.now())
		return
	})
	return policy, err
}

func readPolicy(ctx context.Context, store postgres.UserOperationsStore, nodeID uuid.UUID, username string, now time.Time) (Policy, error) {
	month := monthStart(now)
	v, err := store.Policy(ctx, nodeID, username, month)
	if errors.Is(err, database.ErrNotFound) {
		return Policy{}, ErrNotFound
	}
	if err != nil {
		return Policy{}, err
	}
	policy := Policy{NodeID: nodeID, Username: username, QuotaPeriod: v.QuotaPeriod, QuotaDirection: v.QuotaDirection, QuotaBytes: v.QuotaBytes, ExpiresAt: v.ExpiresAt, Version: v.Version, PeriodStart: v.PeriodStart, ObservedRXBytes: v.ObservedRXBytes, ObservedTXBytes: v.ObservedTXBytes, ObservedAt: v.ObservedAt}
	policy.Exceeded = quotaValue(policy.QuotaDirection, policy.ObservedRXBytes, policy.ObservedTXBytes) >= policy.QuotaBytes && policy.QuotaPeriod != "none"
	policy.Expired = v.ExpiresAt != nil && !v.ExpiresAt.After(now)
	triggerPending := (policy.Exceeded || policy.Expired) && v.DesiredEnabled
	observedMatches := v.ObservedEnabled != nil && v.ObservedRevision != nil && *v.ObservedEnabled == v.DesiredEnabled && *v.ObservedRevision == v.DesiredRevision
	switch {
	case observedMatches && !triggerPending:
		policy.Convergence = "converged"
	case v.NodeStatus == "offline":
		policy.Convergence = "offline_pending"
	case v.OperationState != nil && slices.Contains([]string{"queued", "dispatched", "accepted", "running", "offline_pending"}, *v.OperationState):
		policy.Convergence = "pending"
	case triggerPending:
		policy.Convergence = "pending"
	default:
		policy.Convergence = "drifted"
	}
	return policy, nil
}

// RunOnce compensates missed expiry/quota scans and submits at most the
// configured global command limit.
func (s *Service) RunOnce(ctx context.Context) error {
	var active int
	if err := s.withStore(ctx, func(store postgres.UserOperationsStore) (err error) {
		active, err = store.ActiveOperations(ctx)
		return
	}); err != nil {
		return err
	}
	remaining := max(0, s.batchSize-active)
	used, err := s.resetMonthlyPolicies(ctx, remaining)
	if err != nil {
		return err
	}
	remaining -= used
	if remaining > 0 {
		if _, err := s.enforcePolicies(ctx, remaining); err != nil {
			return err
		}
	}
	return nil
}

type policyTransition struct {
	kind             userstate.MutationKind
	reason           string
	alreadySatisfied func(userstore.Candidate) bool
	candidates       func(postgres.UserOperationsStore, context.Context, time.Time, time.Time, int, *uuid.UUID, string) ([]userstore.Candidate, error)
	idempotencyKey   func(userstore.Candidate, time.Time) string
}

func (s *Service) resetMonthlyPolicies(ctx context.Context, limit int) (int, error) {
	return s.runPolicyTransition(ctx, limit, policyTransition{
		kind:             userstate.UserEnable,
		reason:           "monthly quota reset",
		alreadySatisfied: func(item userstore.Candidate) bool { return item.Enabled },
		candidates:       postgres.UserOperationsStore.ResetCandidates,
		idempotencyKey: func(item userstore.Candidate, month time.Time) string {
			return operationIdempotencyKey("policy-reset", item.NodeID.String(), item.Username, fmt.Sprint(item.PolicyVersion), month.Format(time.RFC3339))
		},
	})
}

func (s *Service) withStore(ctx context.Context, change func(postgres.UserOperationsStore) error) error {
	return postgres.Within(ctx, s.backend, pgx.ReadCommitted, func(tx *postgres.Tx) error {
		return change(tx.UserOperationsStore())
	})
}

func (s *Service) enforcePolicies(ctx context.Context, limit int) (int, error) {
	return s.runPolicyTransition(ctx, limit, policyTransition{
		kind:             userstate.UserDisable,
		reason:           "quota or expiry policy enforcement",
		alreadySatisfied: func(item userstore.Candidate) bool { return !item.Enabled },
		candidates:       postgres.UserOperationsStore.EnforcementCandidates,
		idempotencyKey: func(item userstore.Candidate, _ time.Time) string {
			return operationIdempotencyKey("policy", item.NodeID.String(), item.Username, fmt.Sprint(item.PolicyVersion), item.Cause, item.PeriodStart.UTC().Format(time.RFC3339))
		},
	})
}

func (s *Service) runPolicyTransition(ctx context.Context, limit int, spec policyTransition) (int, error) {
	if limit <= 0 {
		return 0, nil
	}
	now := s.now().UTC()
	month := monthStart(now)
	var candidates []userstore.Candidate
	err := s.withStore(ctx, func(store postgres.UserOperationsStore) (err error) {
		candidates, err = spec.candidates(store, ctx, now, month, limit, nil, "")
		return
	})
	if err != nil {
		return 0, err
	}
	processed := 0
	for _, item := range candidates {
		key := spec.idempotencyKey(item, month)
		legacyReplay := spec.alreadySatisfied(item)
		sourceVersion := item.UserVersion
		if legacyReplay {
			// Only an exact scheduler intent from the preceding desired version
			// can establish authority for a crash-interrupted old claim.
			sourceVersion--
		}
		var checkedAt time.Time
		op, _, mutateErr := s.users.MutatePolicyEnforcement(ctx, userstate.MutationRequest{
			NodeID: item.NodeID, Kind: spec.kind, Name: item.Username, ExpectedVersion: sourceVersion,
			IdempotencyKey: key, TTL: 24 * time.Hour, ActorID: "scheduler", Reason: spec.reason,
			RequestID: key, Traceparent: tracecontext.NewTraceparent(),
		}, legacyReplay, func(tx *postgres.Tx) error {
			checkedAt = s.now().UTC()
			rows, err := spec.candidates(tx.UserOperationsStore(), ctx, checkedAt, monthStart(checkedAt), 1, &item.NodeID, item.Username)
			if err != nil {
				return err
			}
			if len(rows) == 0 || rows[0].PolicyVersion != item.PolicyVersion || rows[0].UserVersion != item.UserVersion ||
				rows[0].Enabled != item.Enabled || rows[0].Cause != item.Cause || !rows[0].PeriodStart.Equal(item.PeriodStart) {
				return userstate.ErrVersionConflict
			}
			return nil
		}, func(tx *postgres.Tx, operation uuid.UUID) error {
			store := tx.UserOperationsStore()
			if operation == uuid.Nil {
				if err := store.DiscardLegacyEnforcement(ctx, item); err != nil {
					return fmt.Errorf("%w: node=%s user=%q: %w", ErrLegacyCleanup, item.NodeID, item.Username, err)
				}
				return nil
			}
			return store.RecordEnforcement(ctx, item, operation, sourceVersion, checkedAt)
		})
		if mutateErr != nil {
			if errors.Is(mutateErr, userstate.ErrBacklogExceeded) {
				return processed, nil
			}
			if errors.Is(mutateErr, userstate.ErrVersionConflict) || errors.Is(mutateErr, userstate.ErrRevisionPending) || errors.Is(mutateErr, userstate.ErrRevisionRecovery) || errors.Is(mutateErr, userstate.ErrNodeUnavailable) || errors.Is(mutateErr, userstate.ErrCapabilityMissing) || errors.Is(mutateErr, userstate.ErrNotFound) {
				continue
			}
			return processed, mutateErr
		}
		if op.ID != "" {
			processed++
		}
	}
	return processed, nil
}

func validatePolicyRequest(request PolicyRequest) error {
	if request.NodeID == uuid.Nil || !namePattern.MatchString(request.Username) || request.ExpectedVersion < 0 || request.QuotaBytes < 0 || request.QuotaBytes > MaxSafeQuotaBytes || request.IdempotencyKey == "" || len(request.IdempotencyKey) > 128 || strings.TrimSpace(request.ActorID) == "" || strings.TrimSpace(request.Reason) == "" || len(request.Reason) > 512 || request.RequestID == "" || tracecontext.TraceID(request.Traceparent) == "" {
		return ErrInvalidRequest
	}
	if !slices.Contains([]string{"none", "monthly", "lifetime"}, request.QuotaPeriod) || !slices.Contains([]string{"rx", "tx", "rxtx"}, request.QuotaDirection) || (request.QuotaPeriod == "none") != (request.QuotaBytes == 0) {
		return ErrInvalidRequest
	}
	if request.ExpiresAt != nil {
		_, offset := request.ExpiresAt.Zone()
		if offset != 0 || request.ExpiresAt.Nanosecond() != 0 {
			return ErrInvalidRequest
		}
	}
	return nil
}

func policyDigest(request PolicyRequest) canonicalcbor.IntentDigest {
	intent := struct {
		NodeID                      uuid.UUID `json:"node_id"`
		Username, Period, Direction string
		Bytes, Version              int64
		Expires                     *time.Time
	}{request.NodeID, request.Username, request.QuotaPeriod, request.QuotaDirection, request.QuotaBytes, request.ExpectedVersion, request.ExpiresAt}
	return canonicalcbor.NewIntentDigest("user-policy", struct {
		Intent                      any
		ActorIdentity, ActorSession uuid.UUID
		Reason                      string
	}{intent, request.ActorIdentityID, request.ActorSessionID, request.Reason})
}

func quotaValue(direction string, rx, tx int64) int64 {
	switch direction {
	case "rx":
		return rx
	case "tx":
		return tx
	default:
		if rx > 0 && tx > 0 && rx > (1<<63-1)-tx {
			return 1<<63 - 1
		}
		return rx + tx
	}
}

func monthStart(value time.Time) time.Time {
	value = value.UTC()
	return time.Date(value.Year(), value.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func operationIdempotencyKey(parts ...string) string {
	digest := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	// Keep the persisted prefix so scheduler retries replay existing operations.
	return "i14-" + hex.EncodeToString(digest[:])
}

func optionalUUID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}
