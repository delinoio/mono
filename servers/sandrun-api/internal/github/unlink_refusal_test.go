// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"net/http"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// TestUnlinkConfirmsBusyAfterRunnerRefusal checks how unlink reads a 422 from
// the runner DELETE. GitHub documents 422 for validation failures and endpoint
// spam as well, so only the documented busy flag of the runner, read after the
// refusal, lets unlink skip the runner and remove the link. Any other 422 fails
// the unlink with unavailable and keeps the link, the registration and the
// sandbox for a retry.
func TestUnlinkConfirmsBusyAfterRunnerRefusal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// refuse prepares the refusal of the second runner's DELETE. It runs in
		// the delete gate, which holds no fake lock.
		refuse func(w *ghWorld, name string, id int64)
		// busy is true when the refusal is confirmed by the busy flag.
		busy bool
	}{
		{name: "busy runner",
			refuse: func(w *ghWorld, name string, _ int64) { w.gh.SetBusy(name, true) },
			busy:   true},
		{name: "non-busy validation failure",
			refuse: func(w *ghWorld, _ string, _ int64) {
				w.gh.Update(func() { w.gh.FailDelete = http.StatusUnprocessableEntity })
			}},
		{name: "runner gone after the refusal",
			refuse: func(w *ghWorld, _ string, id int64) {
				w.gh.Update(func() { w.gh.FailDelete = http.StatusUnprocessableEntity })
				w.gh.ForgetRunner(id)
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, installationID, first, second := unlinkWorld(t, false)
			target, ok := w.gh.RunnerByName("sandrun-" + second.GetRunnerId())
			if !ok {
				t.Fatal("second runner has no registration")
			}
			// The refusal applies to the second runner only: the first runner's
			// DELETE is accepted, as in a partial unlink.
			w.gh.Update(func() {
				w.gh.DeleteGate = func(id int64) {
					if id == target.ID {
						tc.refuse(w, target.Name, id)
					}
				}
			})

			err := w.unlink(t, installationID)
			w.assertUnlinkRetired(t, first.GetRunnerId())
			if tc.busy {
				if err != nil {
					t.Fatal(err)
				}
				if installationPresent(t, w, installationID) {
					t.Fatal("confirmed busy runner blocked unlink")
				}
				if _, ok := w.gh.RunnerByName(target.Name); !ok || w.os.Active(w.osOrg) != 1 {
					t.Fatal("confirmed busy runner lost its registration or sandbox")
				}
				if calls := w.gh.Calls("get_runner"); calls != 1 {
					t.Fatalf("busy checks = %d, want 1", calls)
				}
				return
			}

			wantCode(t, "unlink after a refusal that is not confirmed busy", err, connect.CodeUnavailable)
			if !installationPresent(t, w, installationID) {
				t.Fatal("an unconfirmed refusal removed the installation link")
			}
			if state := w.runner(t, second.GetRunnerId()).GetState(); state != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
				t.Fatalf("runner whose removal was not confirmed changed state: %v", state)
			}
			if w.os.Active(w.osOrg) != 1 {
				t.Fatalf("active sandboxes = %d, want 1 (the sandbox of the runner whose removal was not confirmed)", w.os.Active(w.osOrg))
			}
			if calls := w.gh.Calls("get_runner"); calls != 1 {
				t.Fatalf("busy checks = %d, want 1", calls)
			}

			// The retry decides again and completes once GitHub accepts the DELETE
			// or confirms the absence.
			w.gh.Update(func() { w.gh.FailDelete, w.gh.DeleteGate = 0, nil })
			if err := w.unlink(t, installationID); err != nil {
				t.Fatal(err)
			}
			if installationPresent(t, w, installationID) || len(w.gh.Runners()) != 0 {
				t.Fatal("retry left the installation or a registration")
			}
			w.assertUnlinkRetired(t, second.GetRunnerId())
			eventually(t, "sandboxes deleted", func() bool { return w.os.Active(w.osOrg) == 0 })
		})
	}
}
