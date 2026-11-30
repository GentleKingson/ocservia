//go:build integration

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	agentv1 "github.com/GentleKingson/ocservia/control-plane/gen/proto/ocserv/platform/agent/v1"
	"github.com/GentleKingson/ocservia/control-plane/internal/audit/auditstore"
	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	"github.com/GentleKingson/ocservia/control-plane/internal/database/connection"
	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
	"github.com/GentleKingson/ocservia/control-plane/internal/telemetry"
	telemetrystore "github.com/GentleKingson/ocservia/control-plane/internal/telemetry/store"
	"github.com/GentleKingson/ocservia/control-plane/internal/testutil"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestDatabaseCoreSmoke(t *testing.T) {
	ownerURL, runtimeURL := os.Getenv("OCSERV_TEST_OWNER_DATABASE_URL"), os.Getenv("OCSERV_TEST_DATABASE_URL")
	if ownerURL == "" || runtimeURL == "" {
		t.Skip("isolated PostgreSQL owner/runtime credentials required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	dir := testutil.PrivateTempDir(t)
	binary := filepath.Join(dir, "ocserv-control")
	if out, err := exec.CommandContext(ctx, "go", "build", "-trimpath", "-buildvcs=false", "-o", binary, "../../../cmd/ocserv-control").CombinedOutput(); err != nil {
		t.Fatalf("build Controller: %v\n%s", err, out)
	}

	envFor := func(dsn string, extra map[string]string) []string {
		vals := map[string]string{
			"OCSERV_ENVIRONMENT":              "test",
			"OCSERV_DATABASE_URL":             dsn,
			"OCSERV_AUDIT_EVENT_KEY_ID":       "test-audit-event-v1",
			"OCSERV_TEST_AUDIT_EVENT_KEY_HEX": strings.Repeat("11", 32),
			"OCSERV_AUDIT_CHECKPOINT_KEY":     strings.Repeat("22", 32),
			"OCSERV_SESSION_KEY":              strings.Repeat("33", 32),
			"OCSERV_LOCAL_AUTH_ENABLED":       "true",
			"OCSERV_RUNTIME_DATABASE_ROLE":    "ocservia_app",
		}
		for k, v := range extra {
			vals[k] = v
		}
		env := append([]string(nil), os.Environ()...)
		for k, v := range vals {
			env = append(env, k+"="+v)
		}
		return env
	}

	if out, err := exec.CommandContext(ctx, binary, "--migrate-only").CombinedOutput(); err == nil {
		_ = out // ensure env-configured run below works
	}
	migrate := exec.CommandContext(ctx, binary, "--migrate-only")
	migrate.Env = envFor(ownerURL, nil)
	if out, err := migrate.CombinedOutput(); err != nil {
		t.Fatalf("owner migrate: %v\n%s", err, out)
	}

	runtime, err := connection.Open(ctx, connection.Options{Environment: "test", URL: runtimeURL})
	testutil.NoError(t, err)
	defer runtime.Close()
	if _, err := runtime.Store.Exec(ctx, `CREATE TABLE startup_forbidden(id int)`); !errors.Is(err, database.ErrPermission) {
		t.Fatalf("runtime DDL was not denied: %v", err)
	}

	prov := exec.CommandContext(ctx, binary, "--provision-management-workspace")
	prov.Env = envFor(ownerURL, nil)
	provOut, err := prov.CombinedOutput()
	if err != nil {
		t.Fatalf("provision workspace: %v\n%s", err, provOut)
	}
	var workspace uuid.UUID
	for _, line := range bytes.Split(provOut, []byte("\n")) {
		var rec struct {
			Msg         string    `json:"msg"`
			WorkspaceID uuid.UUID `json:"workspace_id"`
		}
		if json.Unmarshal(line, &rec) == nil && rec.Msg == "management workspace ready" {
			workspace = rec.WorkspaceID
			break
		}
	}
	if workspace == uuid.Nil {
		t.Fatalf("missing workspace ID in output:\n%s", provOut)
	}

	checkSmokeTransactions(t, ctx, runtime.Store, workspace)
	checkSessionAuditObservations(t, ctx, runtime.Store, workspace)

	pwFile := filepath.Join(dir, "admin-password")
	testutil.NoError(t, os.WriteFile(pwFile, []byte("uncommon setup password for controller administrator"), 0o600))
	boot := exec.CommandContext(ctx, binary, "--bootstrap-local-admin")
	boot.Env = envFor(runtimeURL, map[string]string{
		"OCSERV_LOCAL_BOOTSTRAP_USERNAME":      "process-admin",
		"OCSERV_LOCAL_BOOTSTRAP_PASSWORD_FILE": pwFile,
		"OCSERV_LOCAL_BOOTSTRAP_WORKSPACE_ID":  workspace.String(),
	})
	if out, err := boot.CombinedOutput(); err != nil {
		t.Fatalf("bootstrap local admin: %v\n%s", err, out)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	testutil.NoError(t, err)
	addr := ln.Addr().String()
	_ = ln.Close()

	srv := exec.CommandContext(ctx, binary)
	srv.Env = envFor(runtimeURL, map[string]string{
		"OCSERV_HTTP_ADDRESS":  addr,
		"OCSERV_PUBLIC_ORIGIN": "http://" + addr,
	})
	testutil.NoError(t, srv.Start())
	t.Cleanup(func() {
		_ = srv.Process.Signal(syscall.SIGTERM)
		_ = srv.Wait()
	})

	client := &http.Client{Timeout: 2 * time.Second}
	base := "http://" + addr
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		if resp, err := client.Get(base + "/readyz"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/auth/login",
		strings.NewReader(`{"username":"process-admin","password":"uncommon setup password for controller administrator"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", base)
	resp, err := client.Do(req)
	testutil.NoError(t, err)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || len(resp.Cookies()) != 1 {
		t.Fatalf("smoke login status=%d", resp.StatusCode)
	}
	wsReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/workspaces", nil)
	wsReq.AddCookie(resp.Cookies()[0])
	wsResp, err := client.Do(wsReq)
	testutil.NoError(t, err)
	body, _ := io.ReadAll(wsResp.Body)
	_ = wsResp.Body.Close()
	if wsResp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte("committed workspace")) {
		t.Fatalf("smoke workspace readback: %d %s", wsResp.StatusCode, body)
	}
}

func checkSmokeTransactions(t *testing.T, ctx context.Context, store *postgres.Backend, workspace uuid.UUID) {
	t.Helper()
	rollback := errors.New("rollback smoke transaction")
	for _, commit := range []bool{true, false} {
		name := "committed workspace"
		if !commit {
			name = "rolled back workspace"
		}
		err := database.Within(ctx, store, database.ReadCommitted, func(tx database.Tx) error {
			q := tx.(interface {
				Exec(context.Context, string, ...any) (int64, error)
			})
			if _, err := q.Exec(ctx, `UPDATE workspaces SET name=$1 WHERE id=$2`, name, workspace); err != nil {
				return err
			}
			if !commit {
				return rollback
			}
			return nil
		})
		if commit && err != nil || !commit && !errors.Is(err, rollback) {
			t.Fatal(err)
		}
	}
	var got string
	if err := store.QueryRow(ctx, `SELECT name FROM workspaces WHERE id=$1`, workspace).Scan(&got); err != nil || got != "committed workspace" {
		t.Fatalf("commit/rollback readback: %q %v", got, err)
	}
}

func checkSessionAuditObservations(t *testing.T, ctx context.Context, store *postgres.Backend, workspace uuid.UUID) {
	t.Helper()
	at := time.Now().UTC().Truncate(time.Second)
	node, batch, instance := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	_, err := store.Exec(ctx, `INSERT INTO nodes(id,workspace_id,name,status,created_at,updated_at) VALUES($1,$2,'session audit smoke','active',$3,$3)`, node, workspace, at)
	testutil.NoError(t, err)
	wire := &agentv1.TelemetryBatch{NodeId: node[:], BatchId: batch[:], Sequence: 1,
		Priority: agentv1.TelemetryPriority_TELEMETRY_PRIORITY_CURRENT_HEALTH,
		Snapshot: &agentv1.ObservedSnapshot{ObservedAt: timestamppb.New(at), BootId: "boot", AgentInstanceId: instance[:], AgentVersion: "2.0.0", OcservVersion: "1.4.2", OsRelease: "debian", OcservJson: []byte(`{}`), SystemJson: []byte(`{}`), PathJson: []byte(`{}`)},
		Sessions: []*agentv1.SessionObservation{
			{SessionId: "first-seen", Username: "alice", ClientIp: "192.0.2.1", ConnectedAt: timestamppb.New(at), StartEstimated: proto.Bool(true), BytesInMissing: true},
			{SessionId: "reported", Username: "alice", ClientIp: "192.0.2.2", ConnectedAt: timestamppb.New(at.Add(-time.Minute)), BytesOutMissing: true},
		},
	}
	err = database.Within(ctx, store, database.ReadCommitted, func(tx database.Tx) error {
		q := tx.(interface {
			Exec(context.Context, string, ...any) (int64, error)
		})
		_, err := q.Exec(ctx, `SELECT id FROM nodes WHERE id=$1 FOR NO KEY UPDATE`, node)
		testutil.NoError(t, err)
		svc := telemetry.New(store)
		payload, err := proto.Marshal(wire)
		testutil.NoError(t, err)
		if inserted, err := svc.IngestWireTransaction(ctx, tx, node, payload); inserted || !errors.Is(err, telemetry.ErrInvalidTelemetry) {
			t.Fatalf("missing start source accepted: inserted=%t err=%v", inserted, err)
		}
		wire.Sessions[1].StartEstimated = proto.Bool(false)
		payload, err = proto.Marshal(wire)
		testutil.NoError(t, err)
		if inserted, err := svc.IngestWireTransaction(ctx, tx, node, payload); !inserted || err != nil {
			t.Fatalf("explicit start source rejected: inserted=%t err=%v", inserted, err)
		}
		return nil
	})
	testutil.NoError(t, err)
	_, err = store.Exec(ctx, `INSERT INTO vpn_session_history(node_id,session_id,username,client_ip,connected_at,last_seen_at)
		VALUES($1,'historical','alice','192.0.2.3',$2,$3)`, node, at.Add(-2*time.Minute), at)
	testutil.NoError(t, err)
	err = database.Within(ctx, store, database.ReadCommitted, func(tx database.Tx) error {
		sessions, err := telemetrystore.FromTransaction(tx).Sessions(ctx, node, telemetrystore.SessionQuery{Limit: 10})
		testutil.NoError(t, err)
		if len(sessions) != 2 || sessions[0].StartEstimated == nil || !*sessions[0].StartEstimated ||
			sessions[1].StartEstimated == nil || *sessions[1].StartEstimated {
			t.Errorf("unexpected session start sources: %+v", sessions)
		}
		return err
	})
	testutil.NoError(t, err)
	rows, err := store.AuditStore().VpnAuditRecords(ctx, auditstore.VpnAuditFilter{Kind: "observations", Workspace: workspace, Node: &node, Limit: 10})
	testutil.NoError(t, err)
	if len(rows) != 3 {
		t.Fatalf("want three stable history rows, got %+v", rows)
	}
	first, reported, historical := rows[0], rows[1], rows[2]
	if first.SessionID != "first-seen" || first.StartEstimated == nil || !*first.StartEstimated || first.BytesIn != nil || first.BytesOut == nil || *first.BytesOut != "0" {
		t.Fatalf("first observation lost its start source or counter availability: %+v", first)
	}
	if reported.SessionID != "reported" || reported.StartEstimated == nil || *reported.StartEstimated || reported.BytesOut != nil {
		t.Fatalf("reported connection lost its start source or counter availability: %+v", reported)
	}
	if historical.SessionID != "historical" || historical.StartEstimated != nil {
		t.Fatalf("historical start source must remain unknown: %+v", historical)
	}
	checkSnapshotReconciliation(t, ctx, store, workspace, node, wire, at)
}

// Keep the current view, last-seen history and quota input aligned when a
// complete replacement snapshot leaves a session unchanged or removes it.
func checkSnapshotReconciliation(t *testing.T, ctx context.Context, store *postgres.Backend, workspace, node uuid.UUID, wire *agentv1.TelemetryBatch, at time.Time) {
	t.Helper()
	svc := telemetry.New(store)
	ingest := func(observed time.Time, newBatch bool, wantInserted bool) {
		if newBatch {
			id := uuid.Must(uuid.NewV7())
			wire.BatchId, wire.Sequence = id[:], wire.Sequence+1
		}
		wire.Snapshot.ObservedAt = timestamppb.New(observed)
		payload, err := proto.Marshal(wire)
		testutil.NoError(t, err)
		testutil.NoError(t, database.Within(ctx, store, database.ReadCommitted, func(tx database.Tx) error {
			inserted, err := svc.IngestWireTransaction(ctx, tx, node, payload)
			if err == nil && inserted != wantInserted {
				t.Errorf("inserted=%t, want %t", inserted, wantInserted)
			}
			return err
		}))
	}
	next := at.Add(time.Second)
	wire.Sessions = wire.Sessions[1:]
	wire.Sessions[0].BytesIn = 17
	wire.IpBans = []*agentv1.IpBanObservation{{Ip: "2001:db8::1"}, {Ip: "2001:db8::2"}}
	wire.Users = []*agentv1.UserObservation{{Username: "alice", Enabled: true}}
	wire.Groups = []*agentv1.GroupObservation{{GroupName: "vpn", Members: []string{"alice"}}}
	ingest(next, true, true)
	ingest(next, false, false)
	readAt := next.Add(time.Second)
	wire.IpBans, wire.Users[0].Enabled, wire.Groups[0].Members = wire.IpBans[1:], false, nil
	ingest(readAt, true, true)
	wire.Sessions, wire.IpBans, wire.Users, wire.Groups = nil, nil, nil, nil
	ingest(at, true, true) // A delayed batch must not clear the newer snapshot.
	sessions, _, err := svc.ListSessions(ctx, node, telemetrystore.SessionQuery{Limit: 1, Sort: "connected", Search: "ALICE"})
	testutil.NoError(t, err)
	if len(sessions) != 1 || sessions[0].ID != "reported" || !sessions[0].ObservedAt.Equal(readAt) {
		t.Fatalf("unchanged session did not follow the accepted snapshot: %+v", sessions)
	}
	bans, _, err := svc.ListIPBans(ctx, node, "2001:db8::1", "DB8", 1)
	testutil.NoError(t, err)
	if len(bans) != 1 || bans[0].IP != "2001:db8::2" {
		t.Fatalf("unexpected current bans: %+v", bans)
	}
	var rx int64
	testutil.NoError(t, store.QueryRow(ctx, `SELECT rx_bytes FROM observed_user_usage WHERE node_id=$1 AND username='alice' AND period='lifetime'`, node).Scan(&rx))
	if rx != 17 {
		t.Fatalf("replayed or unchanged observations altered cumulative usage: %d", rx)
	}
	ingest(readAt.Add(time.Second), true, true)
	rows, err := store.AuditStore().VpnAuditRecords(ctx, auditstore.VpnAuditFilter{Kind: "observations", Workspace: workspace, Node: &node, Limit: 10})
	testutil.NoError(t, err)
	if len(rows) != 3 || rows[0].AbsentAt == nil || !rows[0].AbsentAt.Equal(next) ||
		rows[1].AbsentAt == nil || !rows[1].AbsentAt.Equal(readAt.Add(time.Second)) || !rows[1].LastSeenAt.Equal(readAt) {
		t.Fatalf("session history did not preserve last-seen and first-absence bounds: %+v", rows)
	}
}
