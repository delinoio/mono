// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestCreateSandboxSkipsReconciledReservation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		imports bool
		replace bool
	}{
		{name: "create on replacement channel", replace: true},
		{name: "import on replacement channel", imports: true, replace: true},
		{name: "create on current channel after terminal report"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var armed atomic.Bool
			gate := &insertCommitGate{
				matches: func(q pgx.TraceQueryStartData) bool {
					return strings.HasPrefix(q.SQL, "INSERT INTO sandboxes (") && armed.CompareAndSwap(true, false)
				},
				committed: make(chan struct{}),
				resume:    make(chan struct{}),
			}
			var resumeOnce sync.Once
			resume := func() { resumeOnce.Do(func() { close(gate.resume) }) }
			defer resume()
			env := testenv.New(t, func(o *app.Options) {
				cfg := o.DB.Pool.Config()
				cfg.ConnConfig.Tracer = gate
				pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(pool.Close)
				o.DB = &db.DB{Pool: pool}
			})
			org := env.NewOrg("alice")
			var dev *testenv.Device
			var agent *testenv.FakeAgent
			newRequest := func() *ownsandv1.CreateSandboxRequest {
				req := createReq(org.ID)
				req.Placement = &ownsandv1.Placement{DeviceId: &dev.ID}
				return req
			}
			if tc.imports {
				var snapshotID string
				snapshotID, dev, agent = importFixture(t, env, org)
				newRequest = func() *ownsandv1.CreateSandboxRequest { return importCreateReq(org.ID, snapshotID, dev.ID) }
			} else {
				dev, agent = setupLastSlotAgent(t, env, org)
			}

			req := newRequest()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			type outcome struct {
				response *connect.Response[ownsandv1.CreateSandboxResponse]
				err      error
			}
			result := make(chan outcome, 1)
			armed.Store(true)
			go func() {
				res, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
				result <- outcome{response: res, err: err}
			}()
			select {
			case <-gate.committed:
			case got := <-result:
				t.Fatalf("create returned before the commit gate: %v", got.err)
			case <-ctx.Done():
				t.Fatal("create did not reach the commit gate")
			}

			id := reservedSandboxID(t, env, req)
			if tc.replace {
				agent = env.NewFakeAgent(dev)
				agent.Connect()
			} else {
				agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE)
				seq := agent.SendStateReport()
				agent.WaitFor("terminal state report acknowledgement", func(e *ownsandv1.AgentEnvelope) bool {
					return e.GetStateAck().GetStateReport().GetReportSequence() == seq
				})
			}
			assertTerminal := func(sb *ownsandv1.Sandbox) {
				t.Helper()
				if sb.GetSandboxId() != id || sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED ||
					sb.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
					t.Fatalf("sandbox = %v, want %s failed with LOST_ON_DEVICE", sb, id)
				}
			}
			assertTerminal(getSandbox(t, org.OwnerClient, org.ID, id))

			resume()
			select {
			case got := <-result:
				if got.err != nil {
					t.Fatal(got.err)
				}
				assertTerminal(got.response.Msg.GetSandbox())
			case <-ctx.Done():
				t.Fatal("create did not return after the commit gate released")
			}
			replay, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
			if err != nil {
				t.Fatal(err)
			}
			assertTerminal(replay.Msg.GetSandbox())
			assertNoCreateCommands(t, agent, firstNoCreateSequence)

			next, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(newRequest()))
			if err != nil {
				t.Fatal(err)
			}
			nextID := next.Msg.GetSandbox().GetSandboxId()
			waitState(t, org.OwnerClient, org.ID, nextID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
			var imports, creates int
			for _, cmd := range agent.Commands() {
				if cmd.GetImportSnapshot() != nil {
					imports++
				}
				if cmd.GetCreateSandbox().GetSandboxId() == nextID {
					creates++
				}
			}
			if creates != 1 || (imports == 1) != tc.imports || imports > 1 {
				t.Fatalf("current channel received %d creates for the new sandbox and %d imports", creates, imports)
			}
		})
	}
}
