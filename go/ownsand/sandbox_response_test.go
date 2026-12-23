// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// resourceControlPlane answers every sandbox and snapshot RPC with a
// successful response. It carries the resource only when empty is false, so a
// test can compare a response that lacks the resource with one that has it.
// The response flags are atomic because the handler goroutines of the HTTP
// server read them while the test goroutine switches the response shape.
type resourceControlPlane struct {
	ownsandv1connect.UnimplementedSandboxServiceHandler
	ownsandv1connect.UnimplementedSnapshotServiceHandler
	sandboxID   string
	orgID       string
	snapshotID  string
	empty       atomic.Bool
	emptyID     atomic.Bool // CreateSandbox returns a sandbox whose sandbox_id is empty
	emptySnapID atomic.Bool // CreateSnapshot returns a snapshot whose snapshot_id is empty
	createCalls atomic.Int32
	getCalls    atomic.Int32
	snapCalls   atomic.Int32
}

func (f *resourceControlPlane) sandbox(state ownsandv1.SandboxState) *ownsandv1.Sandbox {
	if f.empty.Load() {
		return nil
	}
	return &ownsandv1.Sandbox{SandboxId: f.sandboxID, OrganizationId: f.orgID, State: state, Labels: map[string]string{"k": "v"}}
}

func (f *resourceControlPlane) CreateSandbox(context.Context, *connect.Request[ownsandv1.CreateSandboxRequest]) (*connect.Response[ownsandv1.CreateSandboxResponse], error) {
	f.createCalls.Add(1)
	sb := f.sandbox(ownsandv1.SandboxState_SANDBOX_STATE_CREATING)
	if f.emptyID.Load() && sb != nil {
		sb.SandboxId = ""
	}
	return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: sb}), nil
}

func (f *resourceControlPlane) GetSandbox(context.Context, *connect.Request[ownsandv1.GetSandboxRequest]) (*connect.Response[ownsandv1.GetSandboxResponse], error) {
	f.getCalls.Add(1)
	return connect.NewResponse(&ownsandv1.GetSandboxResponse{Sandbox: f.sandbox(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)}), nil
}

func (f *resourceControlPlane) PauseSandbox(context.Context, *connect.Request[ownsandv1.PauseSandboxRequest]) (*connect.Response[ownsandv1.PauseSandboxResponse], error) {
	return connect.NewResponse(&ownsandv1.PauseSandboxResponse{Sandbox: f.sandbox(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)}), nil
}

func (f *resourceControlPlane) ResumeSandbox(context.Context, *connect.Request[ownsandv1.ResumeSandboxRequest]) (*connect.Response[ownsandv1.ResumeSandboxResponse], error) {
	return connect.NewResponse(&ownsandv1.ResumeSandboxResponse{Sandbox: f.sandbox(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)}), nil
}

func (f *resourceControlPlane) DeleteSandbox(context.Context, *connect.Request[ownsandv1.DeleteSandboxRequest]) (*connect.Response[ownsandv1.DeleteSandboxResponse], error) {
	return connect.NewResponse(&ownsandv1.DeleteSandboxResponse{Sandbox: f.sandbox(ownsandv1.SandboxState_SANDBOX_STATE_DELETED)}), nil
}

func (f *resourceControlPlane) CreateSnapshot(context.Context, *connect.Request[ownsandv1.CreateSnapshotRequest]) (*connect.Response[ownsandv1.CreateSnapshotResponse], error) {
	f.snapCalls.Add(1)
	if f.empty.Load() {
		return connect.NewResponse(&ownsandv1.CreateSnapshotResponse{}), nil
	}
	snap := &ownsandv1.Snapshot{SnapshotId: f.snapshotID}
	if f.emptySnapID.Load() {
		snap = &ownsandv1.Snapshot{State: ownsandv1.SnapshotState_SNAPSHOT_STATE_CREATING}
	}
	return connect.NewResponse(&ownsandv1.CreateSnapshotResponse{Snapshot: snap}), nil
}

// startResourceControlPlane serves the fake over h2c and returns a client for
// it and the sandbox handle.
func startResourceControlPlane(t *testing.T, empty bool) (*resourceControlPlane, *Client, *Sandbox) {
	t.Helper()
	cp := &resourceControlPlane{sandboxID: mustID(t), orgID: mustID(t), snapshotID: mustID(t)}
	cp.empty.Store(empty)
	mux := http.NewServeMux()
	mux.Handle(ownsandv1connect.NewSandboxServiceHandler(cp))
	mux.Handle(ownsandv1connect.NewSnapshotServiceHandler(cp))
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	c, err := New(Options{BaseURL: srv.URL, APIKey: testAPIKey, OrganizationID: cp.orgID, Transport: TransportRelay, LookupEnv: func(string) (string, bool) { return "", false }})
	if err != nil {
		t.Fatal(err)
	}
	c.timing = testTiming()
	s, err := c.Sandbox("", cp.sandboxID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return cp, c, s
}

// TestCreateSandboxEmptySandboxID checks that a successful reply whose sandbox
// has no sandbox_id is a terminal error with no handle and one create RPC,
// while a reply with an identifier still returns a usable handle.
func TestCreateSandboxEmptySandboxID(t *testing.T) {
	t.Parallel()
	t.Run("empty id", func(t *testing.T) {
		cp, c, _ := startResourceControlPlane(t, false)
		cp.emptyID.Store(true)
		sb, err := c.CreateSandbox(context.Background(), validParams())
		if err == nil {
			t.Fatal("CreateSandbox accepted a sandbox without a sandbox_id")
		}
		if sb != nil {
			t.Fatalf("CreateSandbox returned a handle with an error: %+v", sb)
		}
		if !strings.Contains(err.Error(), "sandbox_id") {
			t.Fatalf("error does not name the missing sandbox_id: %v", err)
		}
		if n := cp.createCalls.Load(); n != 1 {
			t.Fatalf("CreateSandbox sent %d create RPCs, want exactly 1", n)
		}
	})
	t.Run("valid id", func(t *testing.T) {
		cp, c, _ := startResourceControlPlane(t, false)
		sb, err := c.CreateSandbox(context.Background(), validParams())
		if err != nil || sb == nil || sb.ID() != cp.sandboxID {
			t.Fatalf("CreateSandbox = %+v, %v; want a handle for %q", sb, err, cp.sandboxID)
		}
		t.Cleanup(func() { _ = sb.Close() })
	})
	t.Run("absent sandbox", func(t *testing.T) {
		cp, c, _ := startResourceControlPlane(t, true)
		sb, err := c.CreateSandbox(context.Background(), validParams())
		if err == nil || sb != nil || !strings.Contains(err.Error(), "no sandbox") {
			t.Fatalf("CreateSandbox = %+v, %v; want the absent-sandbox error", sb, err)
		}
		if n := cp.createCalls.Load(); n != 1 {
			t.Fatalf("CreateSandbox sent %d create RPCs, want 1", n)
		}
	})
}

// TestSnapshotEmptySnapshotID checks that a successful reply whose snapshot
// has no snapshot_id is a terminal error with no snapshot and one RPC, while a
// reply with an identifier returns the snapshot unchanged and an absent
// snapshot keeps its own error.
func TestSnapshotEmptySnapshotID(t *testing.T) {
	t.Parallel()
	t.Run("empty id", func(t *testing.T) {
		cp, _, s := startResourceControlPlane(t, false)
		cp.emptySnapID.Store(true)
		snap, err := s.Snapshot(context.Background())
		if err == nil {
			t.Fatal("Snapshot accepted a snapshot without a snapshot_id")
		}
		if snap != nil {
			t.Fatalf("Snapshot returned a record with an error: %+v", snap)
		}
		if !strings.Contains(err.Error(), "snapshot_id") {
			t.Fatalf("error does not name the missing snapshot_id: %v", err)
		}
		if kind, _ := classify(context.Background(), err); kind != failTerminal {
			t.Fatalf("error is not terminal: %v", err)
		}
		if n := cp.snapCalls.Load(); n != 1 {
			t.Fatalf("Snapshot sent %d CreateSnapshot RPCs, want exactly 1", n)
		}
	})
	t.Run("valid id", func(t *testing.T) {
		cp, _, s := startResourceControlPlane(t, false)
		snap, err := s.Snapshot(context.Background())
		if err != nil || snap == nil || snap.GetSnapshotId() != cp.snapshotID {
			t.Fatalf("Snapshot = %+v, %v; want a snapshot with ID %q", snap, err, cp.snapshotID)
		}
	})
	t.Run("absent snapshot", func(t *testing.T) {
		cp, _, s := startResourceControlPlane(t, true)
		snap, err := s.Snapshot(context.Background())
		if err == nil || snap != nil || !strings.Contains(err.Error(), "no snapshot") || strings.Contains(err.Error(), "snapshot_id") {
			t.Fatalf("Snapshot = %+v, %v; want the absent-snapshot error", snap, err)
		}
		if n := cp.snapCalls.Load(); n != 1 {
			t.Fatalf("Snapshot sent %d CreateSnapshot RPCs, want 1", n)
		}
	})
}

// TestMissingResourceResponses checks that a successful response without its
// sandbox or snapshot is an error, and that a response with the resource keeps
// the current result.
func TestMissingResourceResponses(t *testing.T) {
	t.Parallel()
	calls := map[string]func(*testing.T, *Client, *Sandbox) (hasResource bool, err error){
		"CreateSandbox": func(t *testing.T, c *Client, _ *Sandbox) (bool, error) {
			sb, err := c.CreateSandbox(context.Background(), validParams())
			if err == nil && (sb == nil || sb.ID() == "") {
				t.Fatalf("CreateSandbox returned an empty handle without an error: %+v", sb)
			}
			return sb != nil, err
		},
		"Get": func(_ *testing.T, _ *Client, s *Sandbox) (bool, error) {
			sb, err := s.Get(context.Background())
			return sb != nil, err
		},
		"Pause": func(_ *testing.T, _ *Client, s *Sandbox) (bool, error) {
			sb, err := s.Pause(context.Background())
			return sb != nil, err
		},
		"Resume": func(_ *testing.T, _ *Client, s *Sandbox) (bool, error) {
			sb, err := s.Resume(context.Background())
			return sb != nil, err
		},
		"Delete": func(_ *testing.T, _ *Client, s *Sandbox) (bool, error) {
			sb, err := s.Delete(context.Background())
			return sb != nil, err
		},
		"Snapshot": func(_ *testing.T, _ *Client, s *Sandbox) (bool, error) {
			snap, err := s.Snapshot(context.Background())
			return snap != nil, err
		},
	}
	for name, call := range calls {
		t.Run(name+"/without resource", func(t *testing.T) {
			cp, c, s := startResourceControlPlane(t, false)
			// Seed the handle with a populated record, then switch the fake to
			// replies without the resource. Info of a handle that never held a
			// record is nil, so only a retained record passes the check below.
			seeded := seedRecord(t, s)
			cp.empty.Store(true)
			hasResource, err := call(t, c, s)
			if err == nil {
				t.Fatalf("%s accepted a response without its resource", name)
			}
			if hasResource {
				t.Fatalf("%s returned a resource with the error", name)
			}
			if !strings.Contains(err.Error(), "response carried no") {
				t.Fatalf("%s error does not name the missing resource: %v", name, err)
			}
			if kind, _ := classify(context.Background(), err); kind != failTerminal {
				t.Fatalf("%s error is not terminal: %v", name, err)
			}
			if name == "CreateSandbox" && cp.createCalls.Load() != 1 {
				t.Fatalf("CreateSandbox retried a malformed response %d times", cp.createCalls.Load())
			}
			if info := s.Info(); !proto.Equal(info, seeded) {
				t.Fatalf("%s changed the handle record: %v, want %v", name, info, seeded)
			}
		})
		t.Run(name+"/with resource", func(t *testing.T) {
			_, c, s := startResourceControlPlane(t, false)
			hasResource, err := call(t, c, s)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if !hasResource {
				t.Fatalf("%s returned no resource", name)
			}
		})
	}
}

// seedRecord fills the handle's record with a successful Get and returns a
// copy of it. The record is populated, so a later check can tell a retained
// record from a cleared or never-set one.
func seedRecord(t *testing.T, s *Sandbox) *ownsandv1.Sandbox {
	t.Helper()
	if _, err := s.Get(context.Background()); err != nil {
		t.Fatal(err)
	}
	seeded := s.Info()
	if seeded.GetSandboxId() == "" || seeded.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED || len(seeded.GetLabels()) == 0 {
		t.Fatalf("seeded record is not populated: %v", seeded)
	}
	return seeded
}

// TestDeleteWithoutSandboxClosesThePeerSession checks that a Delete whose
// successful reply has no sandbox returns the missing-sandbox error and still
// closes the installed peer-to-peer session, before any test cleanup runs.
func TestDeleteWithoutSandboxClosesThePeerSession(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	s := cp.handle(t, cp.client(t, TransportAuto))
	res, r := runExec(t, s)
	checkLines(t, res, r, 3)
	if s.installedSession() == nil {
		t.Fatal("no session installed before Delete")
	}
	seeded := s.Info()

	cp.mu.Lock()
	cp.emptyDelete = true
	cp.mu.Unlock()
	_, err := s.Delete(context.Background())
	if err == nil || !strings.Contains(err.Error(), "response carried no sandbox") {
		t.Fatalf("Delete error = %v, want the missing-sandbox error", err)
	}
	if kind, _ := classify(context.Background(), err); kind != failTerminal {
		t.Fatalf("Delete error is not terminal: %v", err)
	}
	if s.installedSession() != nil {
		t.Fatal("the peer session stayed installed after a Delete with an empty reply")
	}
	waitFor(t, "the session peer to see the close", func() bool { return answererClosed(cp, 0) })
	if info := s.Info(); !proto.Equal(info, seeded) {
		t.Fatalf("Delete changed the handle record: %v, want %v", info, seeded)
	}
	// The empty reply still deleted the sandbox on the server side.
	cp.mu.Lock()
	state := cp.state
	cp.mu.Unlock()
	if state != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("server sandbox state = %v, want DELETED", state)
	}
	// The closed handle rejects a later peer-to-peer operation.
	_, err = s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
	requireHandleClosed(t, err)
}

// TestWaitStableStopsOnMissingResource checks that a missing sandbox in a
// GetSandbox response ends WaitStable with the error and does not poll again.
func TestWaitStableStopsOnMissingResource(t *testing.T) {
	t.Parallel()
	cp, _, s := startResourceControlPlane(t, true)
	// The deadline only keeps a regression from hanging the test: without the
	// check, WaitStable polls a nil sandbox forever.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.WaitStable(ctx); err == nil || !strings.Contains(err.Error(), "response carried no sandbox") {
		t.Fatalf("WaitStable error: %v", err)
	}
	if n := cp.getCalls.Load(); n != 1 {
		t.Fatalf("WaitStable polled %d times", n)
	}
}

// TestInfoIsIsolatedFromCallers checks that the record a successful RPC
// returns, and the record Info returns, are copies: a change to either does
// not change the handle's cached record.
func TestInfoIsIsolatedFromCallers(t *testing.T) {
	t.Parallel()
	calls := map[string]func(context.Context, *Sandbox) (*ownsandv1.Sandbox, error){
		"Get":    func(ctx context.Context, s *Sandbox) (*ownsandv1.Sandbox, error) { return s.Get(ctx) },
		"Pause":  func(ctx context.Context, s *Sandbox) (*ownsandv1.Sandbox, error) { return s.Pause(ctx) },
		"Resume": func(ctx context.Context, s *Sandbox) (*ownsandv1.Sandbox, error) { return s.Resume(ctx) },
		"Delete": func(ctx context.Context, s *Sandbox) (*ownsandv1.Sandbox, error) { return s.Delete(ctx) },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, _, s := startResourceControlPlane(t, false)
			got, err := call(context.Background(), s)
			if err != nil {
				t.Fatal(err)
			}
			want := proto.Clone(got)

			got.State = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
			got.Labels["k"] = "changed"
			got.Labels["extra"] = "x"
			if info := s.Info(); !proto.Equal(info, want) {
				t.Fatalf("changing the %s result changed Info: %v, want %v", name, info, want)
			}

			info := s.Info()
			info.State = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
			info.Labels["k"] = "changed"
			delete(info.Labels, "k")
			if again := s.Info(); !proto.Equal(again, want) {
				t.Fatalf("changing an Info result changed the next Info: %v, want %v", again, want)
			}
		})
	}
}

// TestInfoLaterResponseUpdatesCache checks that a later successful response
// replaces the cached record.
func TestInfoLaterResponseUpdatesCache(t *testing.T) {
	t.Parallel()
	_, _, s := startResourceControlPlane(t, false)
	if _, err := s.Get(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := s.Info().GetState(); got != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("state after Get = %v", got)
	}
	if _, err := s.Pause(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := s.Info().GetState(); got != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("state after Pause = %v", got)
	}
}

// TestInfoNilBeforeAnyRecord checks that Info of a handle without a record
// is nil-safe.
func TestInfoNilBeforeAnyRecord(t *testing.T) {
	t.Parallel()
	s := &Sandbox{}
	if info := s.Info(); info != nil {
		t.Fatalf("Info = %v, want nil", info)
	}
}

// TestInfoConcurrentCallerMutation checks, under the race detector, that a
// caller that changes a returned record does not race with Info readers.
func TestInfoConcurrentCallerMutation(t *testing.T) {
	t.Parallel()
	_, _, s := startResourceControlPlane(t, false)
	got, err := s.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 200 {
			got.Labels["k"] = "changed"
			got.State = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
		}
	}()
	go func() {
		defer wg.Done()
		for range 200 {
			if info := s.Info(); info.GetLabels()["k"] != "v" || info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
				t.Errorf("Info changed with the caller's record: %v", info)
				return
			}
		}
	}()
	wg.Wait()
}
