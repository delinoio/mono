// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// hookedStatusFactory wraps the fake so that a test observes and changes the
// answer of each sandbox status read.
type hookedStatusFactory struct {
	*ownsandfake.Fake
	status func(ctx context.Context, get func() (*ownsandv1.Sandbox, error)) (*ownsandv1.Sandbox, error)
}

func (f hookedStatusFactory) New(orgID, key string) (ownsandclient.Client, error) {
	c, err := f.Fake.New(orgID, key)
	if err != nil {
		return nil, err
	}
	return hookedStatusClient{Client: c, status: f.status}, nil
}

type hookedStatusClient struct {
	ownsandclient.Client
	status func(ctx context.Context, get func() (*ownsandv1.Sandbox, error)) (*ownsandv1.Sandbox, error)
}

func (c hookedStatusClient) GetSandbox(ctx context.Context, id string) (*ownsandv1.Sandbox, error) {
	return c.status(ctx, func() (*ownsandv1.Sandbox, error) { return c.Client.GetSandbox(ctx, id) })
}

// TestStartFailureWriteRejectedPacing rejects the write that records a
// startup failure and checks that the driver waits one full poll interval
// between automatic attempts, then that the runner progresses once writes work
// again.
//
// The fault stays in place until the database has seen a second automatic
// attempt. The cadence is measured inside the database, from the end of one
// rejected attempt to the start of the next (see startFailureProbe), so an early
// retry cannot hide behind the explicit driver kick that completes the
// transition afterwards.
func TestStartFailureWriteRejectedPacing(t *testing.T) {
	t.Parallel()
	const poll = 2 * time.Second
	for _, tc := range []struct {
		name string
		from sandrunv1.RunnerState
		// terminal makes OwnSand report an ended sandbox; otherwise the
		// workspace preparation exits with an error.
		terminal bool
		// driverPoll is the interval that the driver waits between attempts.
		driverPoll time.Duration
		// wantShort marks a mutation check: the driver waits less than poll,
		// so the measurement must report a violation.
		wantShort bool
	}{
		{name: "terminal sandbox", from: sandrunv1.RunnerState_RUNNER_STATE_CREATING, terminal: true, driverPoll: poll},
		{name: "preparation failure", from: sandrunv1.RunnerState_RUNNER_STATE_PREPARING, driverPoll: poll},
		// A retry after half of the interval still passes a check that waits only
		// that long before it releases the fault.
		{name: "terminal sandbox with a shortened interval", from: sandrunv1.RunnerState_RUNNER_STATE_CREATING, terminal: true, driverPoll: poll / 2, wantShort: true},
		{name: "preparation failure with a shortened interval", from: sandrunv1.RunnerState_RUNNER_STATE_PREPARING, driverPoll: poll / 2, wantShort: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := ownsandfake.New()
			provider := hookedStatusFactory{Fake: fake, status: func(_ context.Context, get func() (*ownsandv1.Sandbox, error)) (*ownsandv1.Sandbox, error) {
				sb, err := get()
				if err != nil || !tc.terminal {
					return sb, err
				}
				sb = proto.CloneOf(sb)
				sb.State = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
				return sb, nil
			}}
			timing := testenv.FastWorkTiming()
			timing.SandboxPoll = tc.driverPoll
			w := newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: provider, WorkTiming: &timing})
			var creates, prepares atomic.Int32
			fake.SetCreateHook(func(context.Context) error {
				// Prevent replacement sandboxes once the first attempt fails.
				if creates.Add(1) > 1 {
					return connect.NewWireError(connect.CodeUnavailable, errors.New("fixture allows one sandbox"))
				}
				return nil
			})
			if !tc.terminal {
				fake.SetExec(func(_ context.Context, _ string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
					prepares.Add(1)
					code := int64(1)
					return &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
				}, nil)
			}
			ctx := t.Context()
			pool := w.env.DB.Pool
			const failure = "injected start failure write rejection"
			probe := installStartFailureProbe(t, pool, failure, 0, tc.from)

			profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
			session := w.createSession(t, w.env.User(w.org.Member), profileID)
			requestID := session.GetDevSessionId()
			eventually(t, "the first rejected failure write", func() bool {
				return strings.Contains(w.env.Logs.String(), failure)
			})
			var runnerID string
			if err := pool.QueryRow(ctx, "SELECT runner_id FROM runners WHERE organization_id = $1", w.org.ID).Scan(&runnerID); err != nil {
				t.Fatal(err)
			}
			if got := w.runner(t, runnerID).GetState(); got != tc.from {
				t.Fatalf("state after the rejected failure write = %s, want %s", got, tc.from)
			}
			// Hold the fault through a second automatic attempt: only then does the
			// measurement cover a retry that the driver paced itself.
			eventually(t, "the automatic retry of the rejected failure write", func() bool {
				attempts, _, _ := probe.read(t)
				return attempts >= 2
			})
			// Read the preparations before the attempts: a preparation precedes
			// its attempt, so a driver that repeated the step without waiting
			// would run ahead of the attempts that the database counted.
			preparations := prepares.Load()
			attempts, shortest, ok := probe.read(t)
			if !ok {
				t.Fatal("the probe recorded a retry without a gap")
			}
			err := checkRetryWait(shortest, poll)
			if tc.wantShort && err == nil {
				t.Fatalf("a driver that waits %v between attempts passed the %v cadence check (shortest gap %v)", tc.driverPoll, poll, shortest)
			}
			if !tc.wantShort && err != nil {
				t.Fatal(err)
			}
			if !tc.terminal && (preparations < 1 || int64(preparations) > attempts+1) {
				t.Fatalf("workspace preparations = %d for %d automatic attempts, want one per attempt", preparations, attempts)
			}

			if _, err := pool.Exec(ctx, "DROP TRIGGER reject_start_failure ON runners"); err != nil {
				t.Fatal(err)
			}
			w.l.Engine.RunnerChanged(runnerID)
			w.eventuallyRunner(t, "runner failed with START_FAILED", runnerID, func(r *sandrunv1.Runner) bool {
				return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_FAILED &&
					r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED
			})
			eventually(t, "sandbox deleted", func() bool { return fake.Active(w.osOrg) == 0 })
			w.waitState(t, requestID, sandrunv1.RequestState_REQUEST_STATE_QUEUED)
		})
	}
}
