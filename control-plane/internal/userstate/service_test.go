package userstate

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
	"time"

	userstore "github.com/GentleKingson/ocservia/control-plane/internal/userstate/store"
	"github.com/google/uuid"
)

const testTraceparent = "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"

func TestMutationValidationAndPasswordFingerprintRedaction(t *testing.T) {
	base := MutationRequest{NodeID: uuid.Must(uuid.NewV7()), Kind: UserCreate, Name: "alice", SealedPassword: &SealedSecret{Version: 1, Purpose: "user_password", KeyID: "node-key-1", Ciphertext: bytes.Repeat([]byte{0xa5}, 64)}, IdempotencyKey: "key", ExpectedVersion: 0, TTL: time.Hour, ActorID: "operator", Reason: "ticket", RequestID: "request", Traceparent: testTraceparent}
	if err := validateMutation(base); err != nil {
		t.Fatalf("valid create: %v", err)
	}
	for _, name := range []string{"", "../alice", "alice bob", "alice;id", string(bytes.Repeat([]byte{'a'}, 65))} {
		request := base
		request.Name = name
		if err := validateMutation(request); err == nil {
			t.Fatalf("accepted unsafe name %q", name)
		}
	}
	withoutSecret := base
	withoutSecret.SealedPassword = nil
	if err := validateMutation(withoutSecret); err == nil {
		t.Fatal("accepted missing sealed password")
	}
}

func requestHash(r MutationRequest) [32]byte {
	r.Members = normalizeMembers(r.Members)
	return requestDigest(r).Current
}

func TestMembersAreCanonicalAndRequestHashBindsCiphertext(t *testing.T) {
	request := MutationRequest{NodeID: uuid.Must(uuid.NewV7()), Kind: GroupApply, Name: "staff", Members: []string{"bob", "alice", "bob"}, IdempotencyKey: "key", ExpectedVersion: 0, TTL: time.Hour, ActorID: "operator", Reason: "ticket", RequestID: "request", Traceparent: testTraceparent}
	if got := normalizeMembers(request.Members); len(got) != 2 || got[0] != "alice" || got[1] != "bob" {
		t.Fatalf("members=%v", got)
	}
	secret := request
	secret.Kind = UserCreate
	secret.Name = "alice"
	secret.Members = nil
	secret.SealedPassword = &SealedSecret{Version: 1, Purpose: "user_password", KeyID: "key", Ciphertext: bytes.Repeat([]byte{1}, 32)}
	changed := secret
	changed.SealedPassword = &SealedSecret{Version: 1, Purpose: "user_password", KeyID: "key", Ciphertext: bytes.Repeat([]byte{2}, 32)}
	if requestHash(secret) == requestHash(changed) {
		t.Fatal("idempotency hash did not bind sealed ciphertext")
	}
}

func TestMutationValidationEnforcesTransportSafeGroupCapacity(t *testing.T) {
	members := make([]string, MaxManagedResources)
	for index := range members {
		members[index] = fmt.Sprintf("member%03d", index)
	}
	request := MutationRequest{NodeID: uuid.Must(uuid.NewV7()), Kind: GroupApply, Name: "staff", Members: members, IdempotencyKey: "key", ExpectedVersion: 0, TTL: time.Hour, ActorID: "operator", Reason: "ticket", RequestID: "request", Traceparent: testTraceparent}
	if err := validateMutation(request); err != nil {
		t.Fatalf("maximum supported group rejected: %v", err)
	}
	request.Members = append(request.Members, "overflow")
	if err := validateMutation(request); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("oversized group was not rejected deterministically: %v", err)
	}
}

func TestConvergenceRequiresAppliedRevisionAndPendingWins(t *testing.T) {
	desired, observed := int64(2), int64(1)
	enabled := true
	state := userstore.Resource{
		Kind:             "user",
		NodeStatus:       "active",
		DesiredEnabled:   &enabled,
		ObservedEnabled:  &enabled,
		DesiredVersion:   &desired,
		DesiredRevision:  &desired,
		ObservedRevision: &observed,
	}
	if got := convergence(state); got != "drifted" {
		t.Fatalf("stale applied revision reported %q", got)
	}
	pending := "queued"
	state.OperationState = &pending
	state.NodeStatus = "offline"
	if got := convergence(state); got != "offline_pending" {
		t.Fatalf("offline queued revision reported %q", got)
	}
	state.OperationState = nil
	state.ObservedRevision = &desired
	state.NodeStatus = "active"
	if got := convergence(state); got != "converged" {
		t.Fatalf("matching revision and enabled state reported %q", got)
	}
}

func TestRecoveryMetadataExposesOnlyReplaceableMutationKinds(t *testing.T) {
	failed, rotate := "failed", string(UserPasswordRotate)
	required, kind := recoveryMetadata(&failed, &rotate)
	if !required || kind == nil || *kind != UserPasswordRotate {
		t.Fatalf("failed recovery required=%v kind=%v", required, kind)
	}
	rejected := "rejected"
	required, kind = recoveryMetadata(&rejected, &rotate)
	if !required || kind != nil {
		t.Fatalf("unattested rejection required=%v kind=%v", required, kind)
	}
}
