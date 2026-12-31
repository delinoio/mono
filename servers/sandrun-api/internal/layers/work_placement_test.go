// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

func TestGitHubPlacementQueue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		reason ownsandv1.SandboxEndReason
		state  ownsandv1.SandboxState
	}{
		{"admitted", 0, ownsandv1.SandboxState_SANDBOX_STATE_CREATING},
		{"delete while queued", 0, ownsandv1.SandboxState_SANDBOX_STATE_DELETED},
		{"expired", ownsandv1.SandboxEndReason_SANDBOX_END_REASON_QUEUE_EXPIRED, ownsandv1.SandboxState_SANDBOX_STATE_FAILED},
		{"canceled", ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CANCELED, ownsandv1.SandboxState_SANDBOX_STATE_DELETED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			fake := ownsandfake.New()
			// Hold the installation command so the test can observe PREPARING.
			fake.Exec = func(ctx context.Context, _ string, _ ownsand.ExecParams) (*ownsand.ExecResult, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			timing := work.DefaultTiming()
			timing.SandboxPoll = 20 * time.Millisecond
			w := newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: fake, GitHub: githubAppOptions(t), WorkTiming: &timing})
			w.env.StopBackground()
			spec := devProfileProto("ci", 0, 0)
			spec.WorkloadKind, spec.WorkspacePath = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, ""
			profileID := w.createProfile(t, spec)
			p, err := w.l.Profiles.Get(ctx, w.env.DB.Pool, w.org.ID, profileID)
			if err != nil {
				t.Fatal(err)
			}
			id := api.NewID()
			if err := w.env.DB.InTx(ctx, func(tx pgx.Tx) error {
				_, _, err := w.l.Engine.CreateRequest(ctx, tx, work.NewRequest{Profile: p, Source: work.SourceGitHub, PoolKey: "123", RequestID: id})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			// The wait already spent in SandRun must not be granted again.
			w.env.Clock.Advance(10 * time.Minute)
			// A later profile edit must not demote this queued job.
			if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE runner_profiles SET priority = $1 WHERE runner_profile_id = $2", int16(sandrunv1.Priority_PRIORITY_LOW), profileID); err != nil {
				t.Fatal(err)
			}
			paused := &ownsandv1.Device{DeviceId: "paused", State: ownsandv1.DeviceState_DEVICE_STATE_ONLINE, NewWorkPaused: true}
			mac := &ownsandv1.Device{DeviceId: "mac", State: ownsandv1.DeviceState_DEVICE_STATE_ONLINE, Capabilities: &ownsandv1.DeviceCapabilities{GuestOses: []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_MACOS}}}
			fake.SetDevices(w.osOrg, paused, mac)
			w.l.Engine.Pass(ctx, w.org.ID)
			if fake.Calls("CreateSandbox") != 0 || profileRunnerCount(t, w, profileID, sandrunv1.RunnerState_RUNNER_STATE_CREATING) != 0 {
				t.Fatal("reserved a runner while the only Linux host paused new work")
			}
			fake.SetDevices(w.osOrg, paused, &ownsandv1.Device{DeviceId: "ready", State: ownsandv1.DeviceState_DEVICE_STATE_ONLINE})
			fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.QueueCreates = true })
			fake.SetCreateRequestHook(func(_ context.Context, req *ownsandv1.CreateSandboxRequest) error {
				if wait := req.GetMaxQueueWait().AsDuration(); req.GetPriority() != ownsandv1.SandboxPriority_SANDBOX_PRIORITY_HIGH || wait != 50*time.Minute || req.GetPlacement() != nil {
					t.Errorf("unexpected CI placement: %v", req)
				}
				return nil
			})
			w.l.Engine.Pass(ctx, w.org.ID)
			w.l.Engine.Pass(ctx, w.org.ID)
			boxes := fake.Sandboxes(w.osOrg)
			if len(boxes) != 1 || fake.Calls("CreateSandbox") != 1 || boxes[0].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_QUEUED {
				t.Fatalf("queue reservations: %v", boxes)
			}
			sb := boxes[0]
			runnerID := sb.GetLabels()[ownsandclient.LabelRunnerID]
			// Time in the placement queue can exceed the boot timeout.
			w.env.Clock.Advance(35 * time.Minute)
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = w.l.Engine.RunReconciler(ctx)
			}()
			t.Cleanup(func() { <-done })
			eventually(t, "poll queued sandbox", func() bool { return fake.Calls("GetSandbox") >= 2 })
			if r := w.runner(t, runnerID); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_CREATING || r.GetOwnsandDeviceId() != "" || r.GetOwnsandSandboxId() != sb.GetSandboxId() || fake.Calls("Exec") != 0 {
				t.Fatalf("queued runner: %v", r)
			}
			switch {
			case tc.state == ownsandv1.SandboxState_SANDBOX_STATE_CREATING:
				fake.PlaceSandbox(w.osOrg, sb.GetSandboxId(), "ready")
				w.eventuallyRunner(t, "record placement", runnerID, func(r *sandrunv1.Runner) bool {
					return r.GetOwnsandDeviceId() == "ready" && r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_CREATING
				})
			case tc.reason == 0:
				_, err := w.env.User(w.org.Admin).Work.DeleteRunner(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerRequest{OrganizationId: w.org.ID, RunnerId: runnerID}))
				if err != nil {
					t.Fatal(err)
				}
				if got := fake.Sandboxes(w.osOrg)[0]; got.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CANCELED || got.GetState() != tc.state {
					t.Fatalf("deleted reservation: %v", got)
				}
			default:
				fake.EndSandbox(w.osOrg, sb.GetSandboxId(), tc.reason, tc.state)
				w.eventuallyRunner(t, "record queue exit", runnerID, func(r *sandrunv1.Runner) bool {
					return r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_SANDBOX_ENDED && r.GetOwnsandEndReason() == strings.TrimPrefix(tc.reason.String(), "SANDBOX_END_REASON_")
				})
			}
			req, err := w.l.Engine.GetRequest(ctx, w.env.DB.Pool, w.org.ID, id)
			if err != nil || req.State != sandrunv1.RequestState_REQUEST_STATE_QUEUED || req.StartAttempts != 0 || fake.Calls("Exec") != 0 {
				t.Fatalf("sponsor after placement: %v, %v", req, err)
			}
			if tc.state == ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
				fake.SetRunning(w.osOrg, sb.GetSandboxId())
				w.eventuallyRunner(t, "prepare on the assigned device", runnerID, func(r *sandrunv1.Runner) bool {
					return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_PREPARING && r.GetOwnsandDeviceId() == "ready" && fake.Calls("Exec") == 1
				})
			}
		})
	}
}
