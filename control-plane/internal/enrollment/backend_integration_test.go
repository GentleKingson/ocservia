//go:build integration

package enrollment

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/GentleKingson/ocservia/control-plane/gen/proto/ocserv/platform/agent/v1"
	transportv1 "github.com/GentleKingson/ocservia/control-plane/gen/proto/ocserv/platform/transport/v1"
	"github.com/GentleKingson/ocservia/control-plane/internal/auth"
	"github.com/GentleKingson/ocservia/control-plane/internal/commandauth"
	"github.com/GentleKingson/ocservia/control-plane/internal/connectionowner"
	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
	"github.com/GentleKingson/ocservia/control-plane/internal/ownersession"
	"github.com/GentleKingson/ocservia/control-plane/internal/testfixture"
	"github.com/GentleKingson/ocservia/control-plane/internal/testutil"
	"github.com/GentleKingson/ocservia/control-plane/internal/vpnaudit"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// nativePhase runs only inside the disposable release package fixture.
func nativePhase(t *testing.T, container string, input []byte, args ...string) []byte {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "docker", append([]string{"exec", "-i", container, "bash", "/lifecycle", "--node"}, args...)...)
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("native package phase %s: %v\n%s", args[0], err, out)
	}
	return out
}

func testEndpointAndRequest(t *testing.T, service *Service, workspace uuid.UUID, seed byte, container string) ([]byte, *agentv1.EnrollRequest) {
	t.Helper()
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
	endpoint := slices.Clone(priv.Public().(ed25519.PublicKey))
	if container != "" {
		var err error
		endpoint, err = hex.DecodeString(strings.TrimSpace(string(nativePhase(t, container, nil, "endpoint"))))
		testutil.NoError(t, err)
	}
	if service.installation.Origin == "" {
		testutil.NoError(t, service.ConfigureInstallation(InstallationTrust{
			Origin: "https://controller.example", RelayURL: "https://relay.example", RelayToken: "rrrrrrrrrrrrrrrrrrrrrrrrrrrrrrrr",
		}))
	}
	pool := service.backend.(*postgres.Backend).Pool()
	identity, session := testfixture.InsertWorkspaceAdminSession(t, context.Background(), pool, workspace, "integration")
	token, err := service.CreateInstallationToken(context.Background(), BootstrapTokenSpec{
		WorkspaceID: workspace, Environment: "test", ExpectedEndpointID: endpoint, ExpectedNodeName: "vpn-east",
		ActorID: identity.String(), ActorIdentityID: identity, ActorSessionID: session,
		Reason: "test enrollment", RequestID: uuid.Must(uuid.NewV7()).String(),
	})
	testutil.NoError(t, err)
	child, ok := installationChild(token.Value, service.installation.Origin)
	if !ok {
		t.Fatal("failed deriving installation child token")
	}
	sealing := []*agentv1.SealingKeyDescriptorV1{
		{Version: 1, Purpose: agentv1.SealedSecretPurpose_SEALED_SECRET_PURPOSE_USER_PASSWORD, KeyId: "fixture-user-key-v1", PublicKeySha256: bytes.Repeat([]byte{0x11}, 32)},
		{Version: 1, Purpose: agentv1.SealedSecretPurpose_SEALED_SECRET_PURPOSE_CERTIFICATE_P12_PASSWORD, KeyId: "fixture-p12-key-v1", PublicKeySha256: bytes.Repeat([]byte{0x22}, 32)},
	}
	req := &agentv1.EnrollRequest{
		Token: child, EndpointId: endpoint, AgentVersion: "test", OsRelease: "test", OcservVersion: "test",
		BootId: "boot", AgentInstanceId: testfixture.UUIDBytes(), Capabilities: []string{"ocserv.status.read", "ocserv.user.manage"},
		Environment: "test", Nonce: make([]byte, 16), Time: timestamppb.Now(),
		EnrollmentProtocolMajor: EnrollmentProtocolMajor, EnrollmentProtocolMinor: EnrollmentProtocolMinor,
		SealingKeys: sealing,
	}
	canonical, err := EnrollmentCanonicalV1(req)
	testutil.NoError(t, err)
	signature := ed25519.Sign(priv, canonical)
	if container != "" {
		signature = nativePhase(t, container, canonical, "sign")
	}
	req.Proof = &agentv1.EnrollmentProofV1{Version: EnrollmentProofVersionV1, Signature: signature}
	return endpoint, req
}

func TestEnrollmentBackendIntegration(t *testing.T) {
	runtime, _ := testfixture.OpenIsolated(t, t, "enrollment")
	b := postgres.WrapPool(runtime)
	ctx := context.Background()
	workspace := uuid.New()
	if _, err := b.Exec(ctx, `INSERT INTO workspaces(id,name,slug,created_at,updated_at) VALUES($1,'enrollment',$2,now(),now())`, workspace, workspace.String()); err != nil {
		t.Fatal(err)
	}
	signer, err := commandauth.NewRandomSigner()
	testutil.NoError(t, err)
	s := New(b, "", "test", signer)

	endpoint, req := testEndpointAndRequest(t, s, workspace, 101, os.Getenv("OCSERV_TEST_NATIVE_CONTAINER"))
	testutil.NoError(t, s.ValidateEnrollment(ctx, req))

	ids := make(chan uuid.UUID, 4)
	for range cap(ids) {
		go func() {
			var id uuid.UUID
			if resp, err := s.Enroll(ctx, req); err == nil && resp.GetResult() == agentv1.HandshakeResult_HANDSHAKE_RESULT_ACCEPTED {
				copy(id[:], resp.NodeId)
			}
			ids <- id
		}()
	}
	node := <-ids
	for range cap(ids) - 1 {
		if id := <-ids; id != node || id == uuid.Nil {
			t.Fatal("concurrent enrollment did not recover the same identity")
		}
	}

	checkExpiredEnrollmentReplay(t, s, req, node)

	exported, err := ExportSealingBinding(ctx, b, workspace, node, hex.EncodeToString(endpoint))
	testutil.NoError(t, err)
	var binding struct {
		NodeID uuid.UUID `json:"node_id"`
	}
	if json.Unmarshal(exported, &binding) != nil || binding.NodeID != node {
		t.Fatal("invalid exported binding")
	}

	batch := checkSessionAuthorization(t, s, node, endpoint, req)
	checkRevocationAndReenrollment(t, s, workspace, node, endpoint, batch)
	if _, err := s.Enroll(ctx, req); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("revoked identity recovered through its consumed token: %v", err)
	}
}

// A consumed token is recovery authority for its original binding after expiry.
func checkExpiredEnrollmentReplay(t *testing.T, s *Service, req *agentv1.EnrollRequest, node uuid.UUID) {
	t.Helper()
	clock := s.now
	s.now = func() time.Time { return clock().Add(24 * time.Hour) }
	defer func() { s.now = clock }()
	testutil.NoError(t, s.ValidateEnrollment(t.Context(), req))
	response, err := s.Enroll(t.Context(), req)
	testutil.NoError(t, err)
	if !bytes.Equal(response.NodeId, node[:]) || response.Result != agentv1.HandshakeResult_HANDSHAKE_RESULT_ACCEPTED {
		t.Fatal("expired consumed token did not recover the original active binding")
	}
}

func checkRevocationAndReenrollment(t *testing.T, s *Service, workspace, node uuid.UUID, endpoint []byte, batch *transportv1.StoreVpnAuditRequest) {
	t.Helper()
	ctx := context.Background()
	requester, session := testfixture.InsertWorkspaceAdminSession(t, ctx, s.backend.(*postgres.Backend).Pool(), workspace, "revoke")
	revocation := Revocation{NodeID: node, ActorID: requester.String(), IdentityID: requester, SessionID: session, Reason: "revoke", RequestID: uuid.NewString()}
	container := os.Getenv("OCSERV_TEST_NATIVE_CONTAINER")
	if container != "" {
		der, err := x509.MarshalPKIXPublicKey(s.signer.PublicKey())
		testutil.NoError(t, err)
		nativePhase(t, container, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), "remove", node.String(), hex.EncodeToString(endpoint))
		nativePhase(t, container, nil, "purge")
	}
	_, request := testEndpointAndRequest(t, s, workspace, 102, container)
	if _, err := s.Enroll(ctx, request); !errors.Is(err, ErrLiveNodeName) {
		t.Fatalf("same name before revocation: %v", err)
	}
	if _, err := s.Revoke(ctx, revocation); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if receipt, err := vpnaudit.Ingest(ctx, s.backend, batch); !errors.Is(err, vpnaudit.ErrInactive) || receipt != nil {
		t.Fatalf("retired endpoint received an audit receipt: %v, %v", receipt, err)
	}
	unrelated := revocation
	unrelated.IdentityID = uuid.Must(uuid.NewV7())
	if _, err := s.Revoke(ctx, unrelated); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("unrelated identity authorized revoked-node replay: %v", err)
	}
	if permitted, err := s.CheckEndpoint(ctx, &transportv1.CheckEndpointRequest{EndpointId: endpoint, Alpn: "ocserv-platform/agent/1"}); err != nil || permitted {
		t.Fatalf("revoked endpoint permitted: %v %v", permitted, err)
	}
	response, err := s.Enroll(ctx, request)
	testutil.NoError(t, err)
	if response.Result != agentv1.HandshakeResult_HANDSHAKE_RESULT_ACCEPTED || bytes.Equal(response.NodeId, node[:]) {
		t.Fatal("fresh installation must create a new accepted binding after retirement")
	}
	var retained bool
	err = s.backend.(*postgres.Backend).Pool().QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM nodes n JOIN audit_events a ON a.node_id=n.id WHERE n.id=$1 AND n.name='vpn-east' AND n.status='revoked' AND a.action='node.revoke' AND EXISTS (SELECT 1 FROM vpn_session_events v WHERE v.node_id=n.id AND v.event_id=$2))`, node, batch.Batch.Records[0].EventId).Scan(&retained)
	if err != nil || !retained {
		t.Fatalf("retired node history missing: %v", err)
	}
}

func checkSessionAuthorization(t *testing.T, s *Service, node uuid.UUID, endpoint []byte, req *agentv1.EnrollRequest) *transportv1.StoreVpnAuditRequest {
	t.Helper()
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	manager, err := ownersession.NewManager(s.backend, logger)
	testutil.NoError(t, err)
	s.ownerSessions = manager
	connID := uuid.Must(uuid.NewV7())
	handshake := &agentv1.SessionHandshake{
		ProtocolMajor: ProtocolMajor, ProtocolMinor: ProtocolMinor, AgentVersion: "test",
		NodeId: node[:], EndpointId: endpoint, Capabilities: req.Capabilities,
		MaxMessageSize: 1024, Time: timestamppb.Now(),
	}
	sessionRequest := &transportv1.AuthorizeSessionRequest{RemoteEndpointId: endpoint, Handshake: handshake, ConnectionId: connID[:]}
	resp, err := s.AuthorizeSession(ctx, sessionRequest)
	if err != nil || resp.GetResult() != agentv1.HandshakeResult_HANDSHAKE_RESULT_CAPABILITY_REJECTED || resp.GetSessionGrant() != nil {
		t.Fatalf("missing sealing descriptors did not fail closed: %v %v", resp, err)
	}
	if state, err := connectionowner.ReadState(ctx, s.backend, node); err != nil && !errors.Is(err, connectionowner.ErrNoOwnerRow) || state.Active {
		t.Fatalf("rejected session acquired an owner term: %+v %v", state, err)
	}
	handshake.SealingKeys = req.SealingKeys
	resp, err = s.AuthorizeSession(ctx, sessionRequest)
	if err != nil || resp.GetSessionGrant() == nil || resp.GetSessionGrant().GetSessionEpoch() == 0 {
		t.Fatalf("fenced session failed: %v %v", resp, err)
	}
	firstEpoch := resp.GetSessionGrant().GetSessionEpoch()
	event := &agentv1.VpnAuditRecord{EventId: uuid.NewString(), EventType: "connect", Username: "alice", SessionId: "final", ClientIp: "192.0.2.1", VpnIp: "192.0.2.2", ObservedMs: time.Now().UnixMilli()}
	batch := &transportv1.StoreVpnAuditRequest{NodeId: node[:], EndpointId: endpoint, ConnectionId: connID[:], SessionEpoch: firstEpoch, Batch: &agentv1.VpnAuditBatch{Records: []*agentv1.VpnAuditRecord{event}}}
	failed := &testfixture.CommitFaultBackend{Database: s.backend, Always: true, Err: errors.New("audit commit failed")}
	if receipt, err := vpnaudit.Ingest(ctx, failed, batch); err == nil || receipt != nil {
		t.Fatal("uncommitted final batch was acknowledged")
	}
	receipt, err := vpnaudit.Ingest(ctx, s.backend, batch)
	testutil.NoError(t, err)
	if !slices.Equal(receipt.EventIds, []string{event.EventId}) {
		t.Fatal("missing final audit receipt")
	}
	testutil.NoError(t, manager.CloseSession(ctx, node, connID, firstEpoch))
	if state, err := connectionowner.ReadState(ctx, s.backend, node); err != nil || state.Active {
		t.Fatalf("close session did not release term: %+v %v", state, err)
	}
	return batch
}
