// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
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
// startup failure and checks that the driver waits one poll interval before
// the step repeats, then that the runner progresses once writes work again.
func TestStartFailureWriteRejectedPacing(t *testing.T) {
	t.Parallel()
	const poll = 2 * time.Second
	for _, tc := range []struct {
		name string
		from sandrunv1.RunnerState
		// terminal makes OwnSand report an ended sandbox; otherwise the
		// workspace preparation exits with an error.
		terminal bool
	}{
		{name: "terminal sandbox", from: sandrunv1.RunnerState_RUNNER_STATE_CREATING, terminal: true},
		{name: "preparation failure", from: sandrunv1.RunnerState_RUNNER_STATE_PREPARING},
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
			timing.SandboxPoll = poll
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
			if _, err := pool.Exec(ctx, fmt.Sprintf(`
				CREATE FUNCTION reject_start_failure() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					RAISE EXCEPTION '%s';
				END;
				$$;
				CREATE TRIGGER reject_start_failure BEFORE UPDATE OF state ON runners
				FOR EACH ROW WHEN (OLD.state = %d AND NEW.state = %d)
				EXECUTE FUNCTION reject_start_failure();`, failure, tc.from, sandrunv1.RunnerState_RUNNER_STATE_FAILED)); err != nil {
				t.Fatal(err)
			}

			profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
			session := w.createSession(t, w.env.User(w.org.Member), profileID)
			requestID := session.GetDevSessionId()
			eventually(t, "the first rejected failure write", func() bool {
				return strings.Contains(w.env.Logs.String(), failure)
			})
			// A driver that repeated the step at once would log many rejections.
			time.Sleep(poll / 2)
			if got := strings.Count(w.env.Logs.String(), "runner_start_failure_update_failed"); got != 1 {
				t.Fatalf("rejected failure writes within %v = %d, want 1 before the poll interval elapses", poll/2, got)
			}
			if got := prepares.Load(); !tc.terminal && got != 1 {
				t.Fatalf("workspace preparations within %v = %d, want 1", poll/2, got)
			}
			var runnerID string
			if err := pool.QueryRow(ctx, "SELECT runner_id FROM runners WHERE organization_id = $1", w.org.ID).Scan(&runnerID); err != nil {
				t.Fatal(err)
			}
			if got := w.runner(t, runnerID).GetState(); got != tc.from {
				t.Fatalf("state after the rejected failure write = %s, want %s", got, tc.from)
			}

			if _, err := pool.Exec(ctx, "DROP TRIGGER reject_start_failure ON runners"); err != nil {
				t.Fatal(err)
			}
			w.l.Engine.RunnerChanged(runnerID)
			eventually(t, "runner failed with START_FAILED", func() bool {
				r := w.runner(t, runnerID)
				return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_FAILED &&
					r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED
			})
			eventually(t, "sandbox deleted", func() bool { return fake.Active(w.osOrg) == 0 })
			w.waitState(t, requestID, sandrunv1.RequestState_REQUEST_STATE_QUEUED)
		})
	}
}
