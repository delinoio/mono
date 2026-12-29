// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestGitHubInstallationWritesRecheckMembership(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"link", "update", "unlink"} {
		for _, change := range []struct {
			name string
			sql  string
			args []any
			code connect.Code
		}{
			{name: "removed", sql: "DELETE FROM memberships WHERE organization_id = $1 AND user_id = $2", code: connect.CodeNotFound},
			{name: "demoted", sql: "UPDATE memberships SET role = $3 WHERE organization_id = $1 AND user_id = $2",
				args: []any{int16(sandrunv1.Role_ROLE_MEMBER)}, code: connect.CodePermissionDenied},
		} {
			t.Run(operation+"/"+change.name, func(t *testing.T) {
				var w *ghWorld
				var installationID string
				var runners []*sandrunv1.Runner
				if operation == "unlink" {
					var first, second *sandrunv1.Runner
					w, installationID, first, second = unlinkWorld(t, true)
					runners = []*sandrunv1.Runner{first, second}
				} else {
					w = newGHWorld(t, worldOpts{manualDispatch: true})
				}
				admin := w.env.User(w.org.Admin).GitHub
				var call func(context.Context) error
				switch operation {
				case "link":
					w.gh.AddInstallation(501, "acme", "Organization", "octo")
					client, req := newGitHubLinkAttempt(t, t.Context(), w, w.org, 501, "membership-check-code")
					call = func(ctx context.Context) error {
						_, err := client.LinkGitHubInstallation(ctx, req)
						return err
					}
				case "update":
					inst := w.link(t, 501, "acme")
					call = func(ctx context.Context) error {
						_, err := admin.UpdateGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.UpdateGitHubInstallationRequest{
							OrganizationId: w.org.ID, InstallationId: inst.GetInstallationId(), GithubRunnerGroupId: 7,
						}))
						return err
					}
				case "unlink":
					call = func(ctx context.Context) error {
						_, err := admin.UnlinkGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.UnlinkGitHubInstallationRequest{
							OrganizationId: w.org.ID, InstallationId: installationID,
						}))
						return err
					}
				}
				before, auditsBefore := readGitHubInstallationState(t, w)
				lookupsBefore := w.gh.Calls("get_installation")

				// Admission sees the committed role. PostgreSQL blocks the write's
				// membership check until the fixture commits the role change or removal.
				holder := newGitHubLockFixtureConn(t, t.Context(), w, "membership writer")
				observer := newGitHubLockObserver(t, t.Context(), w)
				tx, err := holder.Begin(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback(t.Context())
				args := append([]any{w.org.ID, w.org.Admin}, change.args...)
				if _, err := tx.Exec(t.Context(), change.sql, args...); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				done := make(chan error, 1)
				go func() { done <- call(ctx) }()
				waitForGitHubTestLockMatchingSQL(t, ctx, observer, []int32{int32(holder.PgConn().PID())},
					"SELECT role FROM memberships%FOR SHARE")
				if err := tx.Commit(ctx); err != nil {
					t.Fatal(err)
				}
				wantCode(t, operation+" after membership change", awaitUnlinkStep(t, operation+" result", done), change.code)

				after, auditsAfter := readGitHubInstallationState(t, w)
				if !proto.Equal(before, after) || auditsAfter != auditsBefore {
					t.Fatalf("denied %s changed installations or audits: %v (%d audits) -> %v (%d audits)", operation, before, auditsBefore, after, auditsAfter)
				}
				if w.gh.Calls("get_installation") != lookupsBefore || w.gh.Calls("delete_runner") != 0 || w.os.Calls("DeleteSandbox") != 0 {
					t.Fatalf("denied %s performed an installation lookup or runner cleanup", operation)
				}
				for _, runner := range runners {
					id := runner.GetRunnerId()
					if got := w.runner(t, id); !proto.Equal(got, runner) {
						t.Fatalf("denied unlink changed runner %v to %v", runner, got)
					}
					if _, ok := w.gh.RunnerByName("sandrun-" + id); !ok {
						t.Fatalf("denied unlink removed the GitHub registration for %s", id)
					}
				}
				if operation == "unlink" {
					for _, id := range []int64{1, 2} {
						if req := w.requestOfJob(t, id); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
							t.Fatalf("denied unlink changed queued job %d: %v", id, req)
						}
					}
				}
			})
		}
	}
}

func readGitHubInstallationState(t *testing.T, w *ghWorld) (*sandrunv1.ListGitHubInstallationsResponse, int) {
	t.Helper()
	resp, err := w.env.User(w.org.Owner).GitHub.ListGitHubInstallations(t.Context(), connect.NewRequest(&sandrunv1.ListGitHubInstallationsRequest{OrganizationId: w.org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	var audits int
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM audit_events WHERE organization_id = $1", w.org.ID).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	return resp.Msg, audits
}
