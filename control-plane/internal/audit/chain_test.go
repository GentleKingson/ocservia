package audit

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
	"github.com/GentleKingson/ocservia/control-plane/internal/testutil"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type verificationBackend struct {
	postgres.Database
	entered, release chan struct{}
	calls            atomic.Int32
	err              error
}

func (b *verificationBackend) BeginTx(ctx context.Context, _ pgx.TxOptions) (pgx.Tx, error) {
	if b.calls.Add(1) == 1 {
		close(b.entered)
		select {
		case <-b.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, b.err
}

func TestVerifyAdmissionBeforeDatabase(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := &verificationBackend{entered: make(chan struct{}), release: make(chan struct{}), err: errors.New("database begin failure")}
	first := make(chan error, 1)
	go func() {
		_, err := NewManager(b, nil).Verify(ctx, uuid.New())
		first <- err
	}()
	select {
	case <-b.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Different managers and workspaces must share admission before opening SQL.
	_, concurrentErr := NewManager(b, nil).Verify(ctx, uuid.New())
	calls := b.calls.Load()
	close(b.release)
	if err := <-first; !errors.Is(err, b.err) {
		t.Fatal("first verification", err)
	}
	if concurrentErr == nil || errors.Is(concurrentErr, b.err) || calls != 1 {
		t.Fatalf("concurrent verification entered database: calls=%d err=%v", calls, concurrentErr)
	}
	if _, err := NewManager(b, nil).Verify(ctx, uuid.New()); !errors.Is(err, b.err) || b.calls.Load() != 2 {
		t.Fatal("failed verification did not release admission", err)
	}
}

func TestChainPayloadIsUnambiguous(t *testing.T) {
	base := ChainRecord{EventID: uuid.Must(uuid.NewV7()), WorkspaceID: uuid.Must(uuid.NewV7()), At: time.Now().UTC(), ActorType: "user", ActorID: "operator", Action: "node.approve", ResourceType: "node", ResourceID: uuid.Must(uuid.NewV7())}
	first := base
	first.RequestID, first.Reason = "a|b", "c"
	second := base
	second.RequestID, second.Reason = "a", "b|c"
	firstPayload, err := encodeChainPayload([]byte("previous"), first)
	testutil.NoError(t, err)
	secondPayload, err := encodeChainPayload([]byte("previous"), second)
	testutil.NoError(t, err)
	if bytes.Equal(firstPayload, secondPayload) {
		t.Fatal("distinct audit fields produced the same payload")
	}
	otherID := first
	otherID.EventID = uuid.Must(uuid.NewV7())
	otherPayload, err := encodeChainPayload([]byte("previous"), otherID)
	testutil.NoError(t, err)
	if bytes.Equal(firstPayload, otherPayload) {
		t.Fatal("distinct audit event IDs produced the same payload")
	}
	otherTrace := first
	otherTrace.TraceID = "0123456789abcdef0123456789abcdef"
	otherPayload, err = encodeChainPayload([]byte("previous"), otherTrace)
	testutil.NoError(t, err)
	if bytes.Equal(firstPayload, otherPayload) {
		t.Fatal("distinct audit trace IDs produced the same payload")
	}
}

func TestLegacyMigrationFixturePayload(t *testing.T) {
	workspaceID := uuid.MustParse("00000000-0000-7000-8000-000000000021")
	eventID := uuid.MustParse("00000000-0000-7000-8000-000000000022")
	payload, err := encodeChainPayload(nil, ChainRecord{
		EventID: eventID, WorkspaceID: workspaceID, At: time.Date(2026, 8, 12, 0, 0, 0, 0, time.UTC),
		ActorType: "controller", ActorID: "legacy", Action: "legacy.event", ResourceType: "workspace",
		ResourceID: workspaceID, RequestID: "legacy-preflight", Result: "succeeded",
	})
	testutil.NoError(t, err)
	expected := `{"previous":null,"event_id":"00000000-0000-7000-8000-000000000022","workspace_id":"00000000-0000-7000-8000-000000000021","occurred_at":"2026-08-12T00:00:00Z","actor_type":"controller","actor_id":"legacy","action":"legacy.event","resource_type":"workspace","resource_id":"00000000-0000-7000-8000-000000000021","request_id":"legacy-preflight","trace_id":"","result":"succeeded","reason":""}`
	if !bytes.Equal(payload, []byte(expected)) {
		t.Fatalf("legacy fixture payload = %s", payload)
	}
}
