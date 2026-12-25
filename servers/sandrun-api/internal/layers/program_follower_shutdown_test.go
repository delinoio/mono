// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// uncertainStartAdapter reserves the program exec and then fails the start with
// an uncertain data path error, so the runner keeps a pending program exec that
// the driver follows without a saved start result.
type uncertainStartAdapter struct{ programAdapter }

func (uncertainStartAdapter) Start(_ context.Context, g *work.Guest) (work.StartResult, error) {
	return work.StartResult{}, &ownsand.DataPathError{Operation: "exec", OperationID: g.ProgramExecID, Err: errors.New("data path lost")}
}

// TestReconcilerJoinsProgramFollower checks that stopping the reconciler waits
// for a program follower that is still inside AttachExec after cancellation,
// so the lease holder does not release the lease while the follower can still
// attach to the exec.
func TestReconcilerJoinsProgramFollower(t *testing.T) {
	t.Parallel()
	for _, pending := range []bool{false, true} {
		name := "active runner"
		if pending {
			name = "pending start"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testReconcilerJoinsProgramFollower(t, pending)
		})
	}
}

func testReconcilerJoinsProgramFollower(t *testing.T, pending bool) {
	t.Helper()
	fake := ownsandfake.New()
	l := &layers.Layers{}
	adapter := programAdapter{started: make(chan string, 1)}
	var registered work.Adapter = adapter
	if pending {
		registered = uncertainStartAdapter{adapter}
	}
	env := testenv.New(t, testenv.WithLayerOptions(layers.Options{OwnSand: fake}, l), testenv.WithExtension(func(r *app.Registry) error {
		l.Engine.RegisterAdapter(registered)
		return nil
	}))
	w := &workWorld{world: &world{env: env, fake: fake, l: l, org: env.NewOrg("alice")}, osOrg: api.NewID()}
	fake.AddOrg(w.osOrg, ownsandKey('a'))
	if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	// The gated attach ignores cancellation, as an AttachExec call that is
	// slow to unwind does, and returns only when the gate opens.
	entered := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	gate := make(chan struct{})
	fake.SetExec(nil, func(ctx context.Context, _, execID string, _ ownsand.AttachParams) (*ownsand.ExecResult, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-ctx.Done():
			select {
			case canceled <- struct{}{}:
			default:
			}
		case <-gate:
			return nil, connect.NewWireError(connect.CodeNotFound, errors.New("exec not found"))
		}
		<-gate
		return nil, connect.NewWireError(connect.CodeNotFound, errors.New("exec not found"))
	})
	t.Cleanup(func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	})

	in, err := env.User(w.org.Admin).Integration.CreateAgentIntegration(ctx, connect.NewRequest(&sandrunv1.CreateAgentIntegrationRequest{OrganizationId: w.org.ID,
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR, Name: "cursor",
		Settings:    &sandrunv1.CreateAgentIntegrationRequest_Cursor{Cursor: &sandrunv1.CursorSettings{PoolName: "pool"}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_CursorCredentials{CursorCredentials: &sandrunv1.CursorCredentials{ServiceAccountApiKey: "k"}}}))
	if err != nil {
		t.Fatal(err)
	}
	pp := devProfileProto("agent", 0, 0)
	pp.WorkloadKind, pp.WorkspacePath, pp.AgentIntegrationId = sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION, "", in.Msg.GetIntegration().GetAgentIntegrationId()
	profileID := w.createProfile(t, pp)
	p, err := l.Profiles.Get(ctx, env.DB.Pool, w.org.ID, profileID)
	if err != nil {
		t.Fatal(err)
	}
	err = env.DB.InTx(ctx, func(tx pgx.Tx) error {
		_, _, err := l.Engine.CreateRequest(ctx, tx, work.NewRequest{Profile: p, Source: work.SourceCursor, SourceKey: "cursor-req-join"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	env.App.Service.WorkChanged(w.org.ID)

	if !pending {
		var runnerID string
		select {
		case runnerID = <-adapter.started:
		case <-time.After(15 * time.Second):
			t.Fatal("the program did not start")
		}
		w.eventuallyRunner(t, "WAITING_FOR_WORK", runnerID, func(r *sandrunv1.Runner) bool {
			return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
		})
		if err := l.Engine.MarkBusy(ctx, w.org.ID, runnerID, ""); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-entered:
	case <-time.After(15 * time.Second):
		t.Fatal("the follower did not attach")
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		env.StopBackground()
	}()
	select {
	case <-canceled:
	case <-time.After(15 * time.Second):
		t.Fatal("stopping the reconciler did not cancel the follower")
	}
	select {
	case <-stopped:
		t.Fatal("the reconciler returned while the follower was still inside AttachExec")
	case <-time.After(500 * time.Millisecond):
	}
	close(gate)
	select {
	case <-stopped:
	case <-time.After(15 * time.Second):
		t.Fatal("the reconciler did not return after the follower left AttachExec")
	}
}
