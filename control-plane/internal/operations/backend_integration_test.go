//go:build integration

package operations_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/GentleKingson/ocservia/control-plane/gen/proto/ocserv/platform/agent/v1"
	transportv1 "github.com/GentleKingson/ocservia/control-plane/gen/proto/ocserv/platform/transport/v1"
	"github.com/GentleKingson/ocservia/control-plane/internal/auth"
	"github.com/GentleKingson/ocservia/control-plane/internal/commandauth"
	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
	"github.com/GentleKingson/ocservia/control-plane/internal/operations"
	"github.com/GentleKingson/ocservia/control-plane/internal/privdattestation"
	"github.com/GentleKingson/ocservia/control-plane/internal/testfixture"
	"github.com/GentleKingson/ocservia/control-plane/internal/testutil"
	"github.com/GentleKingson/ocservia/control-plane/internal/transportevents"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type outboxFixture struct {
	backend, owner *postgres.Backend
	workspace      uuid.UUID
	signer         *commandauth.Signer
}

var (
	outboxIdentityID = uuid.MustParse("019aaf00-0000-7000-8000-000000000001")
	outboxSessionID  = uuid.MustParse("019aaf00-0000-7000-8000-000000000002")
	lostCommit       = errors.New("injected lost commit acknowledgement")
)

func outboxPrivdKey(nodeID []byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat(nodeID, 2))
}

func newOutboxFixture(t *testing.T) *outboxFixture {
	t.Helper()
	f := &outboxFixture{workspace: uuid.Must(uuid.NewV7())}
	runtime, owner := testfixture.OpenIsolated(t, t, "dbtest_outbox")
	f.owner, f.backend = postgres.WrapPool(owner), postgres.WrapPool(runtime)
	var err error
	f.signer, err = commandauth.NewRandomSigner()
	testutil.NoError(t, err)
	at := time.Now().UTC()
	f.exec(t, `INSERT INTO workspaces(id,name,slug,created_at,updated_at) VALUES($1,'Outbox test',$2,$3,$4)`, f.workspace, f.workspace.String(), at, at)
	f.exec(t, `INSERT INTO identities(id,issuer,subject,created_at,updated_at) VALUES($1,'local',$2,$3,$3)`, outboxIdentityID, outboxIdentityID.String(), at)
	f.exec(t, `INSERT INTO local_auth_bootstrap(workspace_id,identity_id,created_at) VALUES($1,$2,$3)`, f.workspace, outboxIdentityID, at)
	f.exec(t, `INSERT INTO auth_sessions(id,identity_id,expires_at,created_at) VALUES($1,$2,now()+interval '1 hour',$3)`, outboxSessionID, outboxIdentityID, at)
	return f
}

func (f *outboxFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.owner.Exec(context.Background(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func (f *outboxFixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var count int
	if err := f.owner.QueryRow(context.Background(), query, args...).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func (f *outboxFixture) node(t *testing.T) uuid.UUID {
	t.Helper()
	node := uuid.Must(uuid.NewV7())
	at := time.Now().UTC()
	f.exec(t, `INSERT INTO nodes(id,workspace_id,name,status,created_at,updated_at) VALUES($1,$2,$3,'active',$4,$5)`, node, f.workspace, node.String(), at, at)
	var endpoint [32]byte
	copy(endpoint[:], node[:])
	f.exec(t, `INSERT INTO node_endpoint_keys(node_id,endpoint_id,state,bound_at) VALUES($1,$2,'active',$3)`, node, endpoint[:], at)
	pub := outboxPrivdKey(node[:]).Public().(ed25519.PublicKey)
	f.exec(t, `INSERT INTO node_privd_attestation_keys(node_id,key_id,algorithm,public_key,state,created_at,approved_at,activated_at) VALUES($1,$2,'ed25519',$3,'active',$4,$4,$4)`, node, privdattestation.PublicKeyID(pub), []byte(pub), at)
	f.exec(t, `INSERT INTO node_capabilities(node_id,capability,approved) VALUES($1,$2,true),($1,'ocserv.service.reload',true)`, node, privdattestation.AttestationCapability)
	return node
}

func outboxRequest(node uuid.UUID) operations.CreateRequest {
	return operations.CreateRequest{
		NodeID: node, IdempotencyKey: uuid.NewString(), ExpectedVersion: 1,
		ActorID: outboxIdentityID.String(), ActorIdentityID: outboxIdentityID, ActorSessionID: outboxSessionID,
		Action: "service.reload", Reason: "outbox transaction test", TTL: time.Hour,
		RequestID: uuid.NewString(), Traceparent: "00-" + strings.Repeat("1", 32) + "-" + strings.Repeat("2", 16) + "-01",
		Payload: operations.ServiceReloadPayload{},
	}
}

func TestOutboxBackendIntegration(t *testing.T) {
	f := newOutboxFixture(t)
	ctx := context.Background()
	fault := &testfixture.CommitFaultBackend{Database: f.backend, Err: lostCommit}
	service := operations.New(fault, 1, f.signer)
	request := outboxRequest(f.node(t))

	fault.Arm()
	if _, _, err := service.Create(ctx, request); !errors.Is(err, lostCommit) {
		t.Fatal(err)
	}
	for _, table := range []string{"operations", "commands", "outbox_events", "audit_events", "operation_events"} {
		if n := f.count(t, "SELECT count(*) FROM "+table); n != 0 {
			t.Fatal("partial intent", table, n)
		}
	}

	fault.CommitBeforeFail = true
	fault.Arm()
	created, replay, err := service.Create(ctx, request)
	if err != nil || replay {
		t.Fatal(created, replay, err)
	}
	again, replay, err := service.Create(ctx, request)
	if err != nil || !replay || again.ID != created.ID {
		t.Fatal("idempotent readback", again, replay, err)
	}

	request.Reason = "different intent"
	if _, _, err := service.Create(ctx, request); !errors.Is(err, operations.ErrIdempotencyConflict) {
		t.Fatal(err)
	}

	fault.CommitBeforeFail = false
	fault.Arm()
	if jobs, err := service.Claim(ctx, uuid.Must(uuid.NewV7()), 1, time.Minute); err == nil || len(jobs) != 0 {
		t.Fatal(jobs, err)
	}
	if n := f.count(t, "SELECT count(*) FROM command_attempts"); n != 0 {
		t.Fatal("partial claim", n)
	}

	fault.CommitBeforeFail = true
	fault.Arm()
	jobs, err := service.Claim(ctx, uuid.Must(uuid.NewV7()), 1, time.Minute)
	if err != nil || len(jobs) != 1 {
		t.Fatal("claim failed:", jobs, err)
	}
	if err := service.MarkSent(ctx, jobs[0]); err != nil {
		t.Fatal(err)
	}
	if f.count(t, `SELECT count(*) FROM operation_events WHERE state='dispatched'`) != 1 {
		t.Fatal("duplicate dispatch projection")
	}
	t.Run("lost dispatch commit and late result", func(t *testing.T) { testLateResult(t, f) })

	f.exec(t, `UPDATE auth_sessions SET revoked_at=now() WHERE id=$1`, outboxSessionID)
	if _, _, err := service.Create(ctx, outboxRequest(f.node(t))); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("revoked session created operation: %v", err)
	}
}

func testLateResult(t *testing.T, f *outboxFixture) {
	ctx := context.Background()
	fault := &testfixture.CommitFaultBackend{Database: f.backend, Err: lostCommit}
	s := operations.New(fault, 2, f.signer)
	req := outboxRequest(f.node(t))
	_, _, err := s.Create(ctx, req)
	testutil.NoError(t, err)
	claim := func() operations.Dispatch {
		jobs, err := s.Claim(ctx, uuid.Must(uuid.NewV7()), 1, time.Minute)
		if err != nil || len(jobs) != 1 {
			t.Fatalf("claim = %v, %v", jobs, err)
		}
		return jobs[0]
	}
	first := claim()
	var sent agentv1.CommandEnvelope
	testutil.NoError(t, proto.Unmarshal(first.Envelope, &sent))
	fault.Arm()
	if err := s.MarkSent(ctx, first); !errors.Is(err, lostCommit) {
		t.Fatal("MarkSent", err)
	}
	expireLease := func() {
		f.exec(t, `UPDATE node_command_leases SET leased_until=now() WHERE command_id=$1`, first.CommandID)
	}
	expireLease()
	s = operations.New(f.backend, 2, f.signer)
	testutil.NoError(t, s.Reap(ctx, 3))
	var recovery agentv1.CommandEnvelope
	testutil.NoError(t, proto.Unmarshal(claim().Envelope, &recovery))
	if !bytes.Equal(recovery.CommandId, sent.CommandId) || recovery.DeliveryMode != agentv1.CommandDeliveryMode_COMMAND_DELIVERY_MODE_RECONCILE_ONLY {
		t.Fatal("recovery changed command identity or authorized execution")
	}
	expireLease()
	at := timestamppb.Now()
	payload, err := proto.Marshal(outboxResult(t, &sent, at))
	testutil.NoError(t, err)
	id := uuid.Must(uuid.NewV7())
	var endpoint [32]byte
	copy(endpoint[:], req.NodeID[:])
	event := &transportv1.TransportEvent{EventId: id[:], NodeId: req.NodeID[:], EndpointId: endpoint[:], Type: transportv1.TransportEventType_TRANSPORT_EVENT_TYPE_COMMAND_RESULT, OccurredAt: at, Traceparent: req.Traceparent, Payload: payload}
	ingress := transportevents.New(fault, f.signer)
	fault.Arm()
	if err := ingress.Ingest(ctx, event); !errors.Is(err, lostCommit) {
		t.Fatal("result commit", err)
	}
	cursor, err := ingress.LastEventID(ctx)
	testutil.NoError(t, err)
	if len(cursor) != 0 || f.count(t, `SELECT count(*) FROM agent_command_results`) != 0 {
		t.Fatal("partial result commit")
	}
	testutil.NoError(t, ingress.Ingest(ctx, event))
	testutil.NoError(t, ingress.Ingest(ctx, event))
	cursor, err = ingress.LastEventID(ctx)
	testutil.NoError(t, err)
	if !bytes.Equal(cursor, id[:]) || f.count(t, `SELECT count(*) FROM operation_events WHERE operation_id=$1 AND state='succeeded'`, first.OperationID) != 1 || f.count(t, `SELECT count(*) FROM node_command_leases WHERE command_id=$1`, first.CommandID) != 0 {
		t.Fatal("replayed result failed to close exactly one operation and release its lease")
	}
}

func outboxResult(t *testing.T, command *agentv1.CommandEnvelope, at *timestamppb.Timestamp) *agentv1.CommandResult {
	t.Helper()
	result := &agentv1.CommandResult{CommandId: command.CommandId, IdempotencyKey: command.IdempotencyKey, PayloadSha256: command.SemanticPayloadSha256, SemanticPayloadHashVersion: command.SemanticPayloadHashVersion, State: agentv1.CommandResultState_COMMAND_RESULT_STATE_SUCCEEDED, AcceptedAt: at, CompletedAt: at}
	kind := privdattestation.ResultKind(command, result)
	digest, err := privdattestation.ResultPayloadCBORHash(kind, nil)
	testutil.NoError(t, err)
	key := outboxPrivdKey(command.NodeId)
	receipt := &agentv1.PrivdResultReceiptV1{
		ReceiptVersion: 1, NodeId: command.NodeId, CommandId: command.CommandId, OperationId: command.OperationId, IdempotencyKey: command.IdempotencyKey,
		PrivdAttestationKeyId:      privdattestation.PublicKeyID(key.Public().(ed25519.PublicKey)),
		SemanticPayloadHashVersion: result.SemanticPayloadHashVersion, SemanticPayloadSha256: result.PayloadSha256,
		CommandKind: privdattestation.CommandKind(command), ResultKind: kind, ResultCborSha256: digest[:],
		TerminalState: result.State, AcceptedAt: at, CompletedAt: at, EffectSequence: 1,
	}
	canonical, err := privdattestation.CanonicalReceiptV1(receipt)
	testutil.NoError(t, err)
	result.PrivilegedResultProof = &agentv1.PrivilegedResultProof{Version: 1, ReceiptV1: receipt, Signature: ed25519.Sign(key, canonical)}
	return result
}
