// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

// emptyCreateSuccesses lists the replies of a CreateSandbox success that
// carries no usable sandbox ID. An empty protobuf message decodes to the first.
var emptyCreateSuccesses = []struct {
	name    string
	rewrite func(*ownsandv1.Sandbox) *ownsandv1.Sandbox
}{
	{"omitted sandbox", func(*ownsandv1.Sandbox) *ownsandv1.Sandbox { return nil }},
	{"empty sandbox ID", func(sb *ownsandv1.Sandbox) *ownsandv1.Sandbox { sb.SandboxId = ""; return sb }},
}

// lostCreateRunner creates a sandbox whose CreateSandbox response is lost and
// returns it. The runner has no stored sandbox ID. warm selects a warm
// runner of a profile instead of the runner of a session.
func (w *workWorld) lostCreateRunner(t *testing.T, warm int32) (runnerID string, original *ownsandv1.Sandbox, profileID string, sessionID string) {
	t.Helper()
	// The error is installed before the profile exists: CreateRunnerProfile
	// notifies the running dispatcher before it replies, so a warm profile can
	// create its sandbox at once, and a create that precedes the error would
	// get the real sandbox ID back.
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateResponseError = connect.NewError(connect.CodeDeadlineExceeded, context.DeadlineExceeded)
	})
	profileID = w.createProfile(t, devProfileProto("linux-dev", warm, 0))
	if warm == 0 {
		sessionID = w.createSession(t, w.env.User(w.org.Member), profileID).GetDevSessionId()
	}
	eventually(t, "a sandbox with a lost response", func() bool { return len(w.fake.Sandboxes(w.osOrg)) == 1 })
	original = w.fake.Sandboxes(w.osOrg)[0]
	list, err := w.env.User(w.org.Owner).Work.ListRunners(t.Context(), connect.NewRequest(&sandrunv1.ListRunnersRequest{OrganizationId: w.org.ID}))
	if err != nil || len(list.Msg.GetRunners()) != 1 || list.Msg.GetRunners()[0].GetOwnsandSandboxId() != "" {
		t.Fatalf("runners %v %v", list, err)
	}
	return list.Msg.GetRunners()[0].GetRunnerId(), original, profileID, sessionID
}

// TestDeleteAfterEmptyCreateSuccess keeps a DELETING runner pending when the
// create replay succeeds without a sandbox ID, and deletes the original
// sandbox after a valid reply.
func TestDeleteAfterEmptyCreateSuccess(t *testing.T) {
	t.Parallel()
	for _, tc := range emptyCreateSuccesses {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorkWorld(t, devsession.Timing{})
			runnerID, original, _, sessionID := w.lostCreateRunner(t, 0)
			if _, err := w.env.User(w.org.Member).DevSession.DeleteDevSession(t.Context(), connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{
				OrganizationId: w.org.ID, DevSessionId: sessionID,
			})); err != nil {
				t.Fatal(err)
			}
			// DeleteDevSession can return while the runner is still CREATING:
			// the engine moves it to DELETING on a later pass. A create replay
			// that the CREATING runner sends in between is not a replay of the
			// deleting runner, and it would count as the reply below while the
			// runner is not DELETING yet. The create replies stay lost until
			// the runner is DELETING, so only its own replays reach the rewrite.
			eventually(t, "runner deleting", func() bool {
				return w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETING
			})
			var replies atomic.Int64
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.CreateResponseError = nil
				o.CreateResponseRewrite = func(sb *ownsandv1.Sandbox) *ownsandv1.Sandbox {
					replies.Add(1)
					return tc.rewrite(sb)
				}
			})
			eventually(t, "an empty create reply", func() bool { return replies.Load() > 0 })
			stays(t, "runner deleting after an empty create success", func() bool {
				r := w.runner(t, runnerID)
				return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETING && r.GetOwnsandSandboxId() == "" && w.fake.Calls("DeleteSandbox") == 0
			})
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateResponseRewrite = nil })
			eventually(t, "runner deleted", func() bool { return w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED })
			sandboxes := w.fake.Sandboxes(w.osOrg)
			if len(sandboxes) != 1 || sandboxes[0].GetSandboxId() != original.GetSandboxId() ||
				sandboxes[0].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED ||
				w.runner(t, runnerID).GetOwnsandSandboxId() != original.GetSandboxId() {
				t.Fatalf("sandboxes %v", sandboxes)
			}
		})
	}
}

// TestCleanUpAfterEmptyCreateSuccess covers the inline clean-up of a profile
// deletion: it fails and keeps the runner while the create replay succeeds
// without a sandbox ID, and a retry deletes the original sandbox.
func TestCleanUpAfterEmptyCreateSuccess(t *testing.T) {
	t.Parallel()
	for _, tc := range emptyCreateSuccesses {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorkWorld(t, devsession.Timing{})
			runnerID, original, profileID, _ := w.lostCreateRunner(t, 1)
			var replies atomic.Int64
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.CreateResponseError = nil
				o.CreateResponseRewrite = func(sb *ownsandv1.Sandbox) *ownsandv1.Sandbox {
					replies.Add(1)
					return tc.rewrite(sb)
				}
			})
			admin := w.env.User(w.org.Admin)
			deleteProfile := func() error {
				_, err := admin.Profile.DeleteRunnerProfile(t.Context(), connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
					OrganizationId: w.org.ID, RunnerProfileId: profileID,
				}))
				return err
			}
			if err := deleteProfile(); err == nil {
				t.Fatal("profile deletion succeeded although the create reply had no sandbox ID")
			}
			if replies.Load() == 0 {
				t.Fatal("the clean-up sent no create replay")
			}
			if n := w.fake.Calls("DeleteSandbox"); n != 0 {
				t.Fatalf("%d DeleteSandbox calls after an empty create success", n)
			}
			if r := w.runner(t, runnerID); r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED {
				t.Fatalf("runner ended after an empty create success: %v", r)
			}
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateResponseRewrite = nil })
			var err error
			eventually(t, "profile deletion after a valid reply", func() bool {
				err = deleteProfile()
				return err == nil || connect.CodeOf(err) == connect.CodeNotFound
			})
			if err != nil && !errors.Is(err, context.Canceled) && connect.CodeOf(err) != connect.CodeNotFound {
				t.Fatal(err)
			}
			// The pool can start a replacement runner before the profile goes;
			// the clean-up deletes it too. The original must be among the
			// deleted sandboxes.
			var originalDeleted bool
			for _, sb := range w.fake.Sandboxes(w.osOrg) {
				if sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
					t.Fatalf("sandbox %v survived the profile deletion", sb)
				}
				originalDeleted = originalDeleted || sb.GetSandboxId() == original.GetSandboxId()
			}
			if !originalDeleted {
				t.Fatalf("original sandbox %s was not deleted", original.GetSandboxId())
			}
		})
	}
}
