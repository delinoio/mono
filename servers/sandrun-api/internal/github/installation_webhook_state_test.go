// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/webhook"
)

// A queued delivery reads the unlocked installation row first. When that row
// is SUSPENDED while a verified unsuspend is not yet committed, the delivery
// must wait for the organization lock and decide from the locked state.
func TestWorkflowJobDecidesFromLockedInstallationState(t *testing.T) {
	t.Parallel()
	const (
		active    = sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_ACTIVE
		suspended = sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_SUSPENDED
		deleted   = sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_DELETED
	)
	for _, tc := range []struct {
		name        string
		commitState sandrunv1.GitHubInstallationState // zero means the link row is removed
		wantRequest bool
	}{
		{"unsuspend commits", active, true},
		{"stays suspended", suspended, false},
		{"deleted", deleted, false},
		{"unlinked", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newGHWorld(t, worldOpts{manualDispatch: true})
			w.link(t, 501, "acme")
			w.createProfile(t, ghProfile("linux", 0))
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			pool := w.env.DB.Pool
			if _, err := pool.Exec(ctx, "UPDATE github_installations SET state = $1 WHERE github_installation_id = 501", int16(suspended)); err != nil {
				t.Fatal(err)
			}
			observer := newGitHubLockObserver(t, ctx, w)
			tx := beginGitHubTestBarrier(t, ctx, w, "organization barrier")
			defer rollbackGitHubTestBarrier(t, tx)
			// The organization lock stands in for a verified unsuspend that has
			// not committed: installationEvent takes it before the row update.
			if err := api.LockOrganization(ctx, tx, w.org.ID); err != nil {
				t.Fatal(err)
			}
			delivered := make(chan int, 1)
			go func() {
				_, status := w.gh.Send("workflow_job", job("queued", 501, 1, sandRunLinux, ""))
				delivered <- status
			}()
			// The delivery has read the SUSPENDED snapshot and waits. A delivery
			// that ignores from the unlocked snapshot never waits and fails here.
			waitForInstallationTestBlock(t, ctx, observer, tx.Conn().PgConn().PID(), "queued delivery at the organization lock")

			var err error
			if tc.commitState == 0 {
				_, err = tx.Exec(ctx, "DELETE FROM github_installations WHERE github_installation_id = 501")
			} else {
				_, err = tx.Exec(ctx, "UPDATE github_installations SET state = $1 WHERE github_installation_id = 501", int16(tc.commitState))
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case status := <-delivered:
				if status != http.StatusNoContent {
					t.Fatalf("delivery status = %d, want 204", status)
				}
			case <-ctx.Done():
				t.Fatal("delivery did not finish after the organization lock was released")
			}

			var requests int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM requests WHERE organization_id = $1 AND source_key = '1'", w.org.ID).Scan(&requests); err != nil {
				t.Fatal(err)
			}
			wantRequests, wantIgnored := 0, int64(1)
			if tc.wantRequest {
				wantRequests, wantIgnored = 1, int64(0)
			}
			if requests != wantRequests {
				t.Errorf("requests for the job = %d, want %d", requests, wantRequests)
			}
			if got := w.webhookCounts(t)[string(webhook.ResultIgnored)]; got != wantIgnored {
				t.Errorf("ignored deliveries = %d, want %d", got, wantIgnored)
			}
			if tc.wantRequest {
				if req := w.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
					t.Errorf("request = %v, want QUEUED", req)
				}
			}
		})
	}
}

// Old created and new_permissions_accepted deliveries are recorded and
// ignored. Their payload login must not replace the login that a verified
// lifecycle event stored after a rename.
func TestInstallationWebhookIgnoresHistoricalActionLogin(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	inst := w.link(t, 501, "acme")

	// A verified suspension action stores the current login of the provider.
	w.gh.SetAccountLogin(501, "renamed")
	w.gh.SetSuspended(501, true)
	w.send(t, "installation", installationEvent("suspend", 501, "renamed"))
	w.gh.SetSuspended(501, false)
	w.send(t, "installation", installationEvent("unsuspend", 501, "renamed"))
	checkLogin := func(step string) {
		t.Helper()
		var state int16
		var login string
		err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT state, github_account_login FROM github_installations WHERE github_installation_id = 501").Scan(&state, &login)
		if err != nil || state != int16(sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_ACTIVE) || login != "renamed" {
			t.Fatalf("%s: state = %d, login = %q, error = %v, want active under renamed", step, state, login, err)
		}
	}
	checkLogin("after the verified unsuspend")

	for _, action := range []string{"created", "new_permissions_accepted"} {
		w.send(t, "installation", installationEvent(action, 501, "acme"))
		checkLogin("after the historical " + action)
	}
	if got := w.webhookCounts(t)[string(webhook.ResultIgnored)]; got != 2 {
		t.Errorf("ignored deliveries = %d, want 2 (the historical created and new_permissions_accepted)", got)
	}
	groups, err := w.env.User(w.org.Admin).GitHub.ListGitHubRunnerGroups(t.Context(), connect.NewRequest(&sandrunv1.ListGitHubRunnerGroupsRequest{
		OrganizationId: w.org.ID, InstallationId: inst.GetInstallationId(),
	}))
	if err != nil || len(groups.Msg.GetRunnerGroups()) != 2 {
		t.Fatalf("runner groups after the historical deliveries = %v, error = %v; want 2 groups under the renamed login", groups, err)
	}
}
