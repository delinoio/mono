// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestLateJITRegistrationCleanup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name             string
		deleteStatus     int
		deleting         bool
		forget           bool
		tokenFailure     bool
		giveUp           bool
		checkLinkRemoval bool
	}{
		{name: "inline 204"},
		{name: "inline 404", forget: true},
		{name: "permanent 403", deleteStatus: http.StatusForbidden},
		{name: "deleted retries 503 and removes registration", deleteStatus: http.StatusServiceUnavailable, checkLinkRemoval: true},
		{name: "deleting retries 429 and confirms absence", deleteStatus: http.StatusTooManyRequests, deleting: true, forget: true},
		{name: "token 404 does not confirm runner absence", tokenFailure: true},
		{name: "deleted gives up", deleteStatus: http.StatusServiceUnavailable, giveUp: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The gated JIT request keeps one application connection while the test
			// needs another.
			w := newGHWorld(t, worldOpts{}, testenv.WithPoolCapacityAtLeast(t, 2))
			w.link(t, 501, "acme")
			w.createProfile(t, ghProfile("linux", 0))

			jitEntered, jitGate := make(chan struct{}), make(chan struct{})
			releaseJIT := sync.OnceFunc(func() { close(jitGate) })
			defer releaseJIT()
			w.gh.Update(func() {
				w.gh.JITGate = func() {
					close(jitEntered)
					<-jitGate
				}
			})
			w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
			waitForLateJITGate(t, jitEntered, "JIT configuration")

			starting := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
			if len(starting) != 1 {
				t.Fatalf("preparing runners = %d, want 1", len(starting))
			}
			id := starting[0].GetRunnerId()
			runnerName := "sandrun-" + id

			deleteEntered, deleteGate := make(chan struct{}), make(chan struct{})
			releaseDelete := sync.OnceFunc(func() { close(deleteGate) })
			defer releaseDelete()
			if tc.deleting {
				signalDelete := sync.OnceFunc(func() { close(deleteEntered) })
				w.os.SetDeleteHook(func(ctx context.Context) error {
					signalDelete()
					select {
					case <-deleteGate:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				})
			}
			w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
			eventually(t, "surplus runner marked for deletion", func() bool {
				return w.runner(t, id).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETING
			})
			// The runner driver is waiting on JIT. Run the sandbox deletion
			// from a separate caller while that response is still gated.
			sandboxDeleted := make(chan struct{})
			go func() {
				defer close(sandboxDeleted)
				w.l.Engine.DeleteSandboxOf(t.Context(), w.org.ID, id)
			}()
			deleted := func() bool {
				r := w.runner(t, id)
				return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED &&
					r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_SURPLUS
			}
			if tc.deleting {
				waitForLateJITGate(t, deleteEntered, "sandbox deletion")
				if r := w.runner(t, id); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETING {
					t.Fatalf("runner state = %s, want DELETING", r.GetState())
				}
			} else {
				waitForLateJITGate(t, sandboxDeleted, "sandbox deletion to finish")
				if !deleted() {
					t.Fatal("the surplus runner did not reach DELETED before the JIT response")
				}
			}

			w.gh.Update(func() {
				w.gh.JITGate = nil
				w.gh.FailDelete = tc.deleteStatus
				if tc.forget && tc.deleteStatus == 0 {
					w.gh.DeleteGate = w.gh.ForgetRunner
				}
				if tc.tokenFailure {
					w.gh.FailInstallationToken = http.StatusNotFound
				}
			})
			if tc.tokenFailure {
				// The JIT request can still use its token. The next request
				// refreshes it because it has less than five minutes left.
				w.env.Clock.Advance(56 * time.Minute)
			}
			releaseJIT()

			readCleanup := func() (githubID int64, pending, removed bool) {
				t.Helper()
				if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT COALESCE(g.github_runner_id, 0), r.sandbox_cleanup, g.registration_removed
					FROM runners r JOIN github_runners g USING (runner_id) WHERE r.runner_id = $1`, id).Scan(&githubID, &pending, &removed); err != nil {
					t.Fatalf("read cleanup: %v", err)
				}
				return githubID, pending, removed
			}
			eventually(t, "late GitHub runner ID committed", func() bool {
				githubID, _, _ := readCleanup()
				return githubID != 0
			})
			githubID, pending, removed := readCleanup()
			retry := tc.tokenFailure || tc.deleteStatus != 0 && tc.deleteStatus != http.StatusForbidden
			removedInline := tc.deleteStatus == 0 && !tc.tokenFailure
			if pending != retry || removed != removedInline {
				t.Fatalf("after inline removal: cleanup pending = %t, registration removed = %t", pending, removed)
			}
			removedEventually := removedInline
			if retry {
				reg, exists := w.gh.RunnerByName(runnerName)
				if !exists || reg.ID != githubID {
					t.Fatalf("stored GitHub runner ID = %d, fake registration = %+v (exists %t)", githubID, reg, exists)
				}
				if tc.deleting {
					releaseDelete()
					waitForLateJITGate(t, sandboxDeleted, "concurrent sandbox deletion to finish")
					if !deleted() {
						t.Fatal("the surplus runner did not reach DELETED after the JIT response")
					}
				}
				eventually(t, "terminal registration removal retried", func() bool {
					if tc.tokenFailure {
						return strings.Count(w.ghLogs.String(), `"op":"create_installation_token","status":404`) >= 2
					}
					return w.gh.Calls("delete_runner") >= 2
				})
				if _, pending, removed := readCleanup(); !pending || removed {
					t.Fatal("terminal retry lost pending registration cleanup")
				}
				if tc.checkLinkRemoval {
					remove := func() error {
						_, err := w.env.User(w.org.Admin).OwnSandLink.RemoveOwnSandLink(t.Context(), connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{
							OrganizationId: w.org.ID,
						}))
						return err
					}
					if err := remove(); err == nil {
						t.Fatal("link removal succeeded while GitHub registration removal was pending")
					}
					link, err := w.env.User(w.org.Admin).OwnSandLink.GetOwnSandLink(t.Context(), connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{
						OrganizationId: w.org.ID,
					}))
					if err != nil || link.Msg.GetLink().GetOwnsandOrganizationId() != w.osOrg {
						t.Fatalf("teardown did not retain OwnSand link: %v", err)
					}
					// Retry link teardown while registration removal can succeed.
					w.gh.Update(func() { w.gh.FailDelete = 0 })
					if err := remove(); err != nil {
						t.Fatalf("retry link removal: %v", err)
					}
					removedEventually = true
				} else if tc.giveUp {
					w.env.Clock.Advance(2 * time.Minute)
					eventually(t, "registration give-up logged", func() bool {
						return strings.Contains(w.env.Logs.String(), "github_runner_removal_given_up")
					})
				} else {
					if tc.forget {
						w.gh.ForgetRunner(githubID)
					}
					w.gh.Update(func() {
						w.gh.FailDelete = 0
						w.gh.FailInstallationToken = 0
					})
					removedEventually = true
				}
			}
			eventually(t, "cleanup settled with the original end reason", func() bool {
				_, pending, removed := readCleanup()
				_, exists := w.gh.RunnerByName(runnerName)
				return deleted() && !pending && removed == removedEventually && exists != removedEventually && w.os.Active(w.osOrg) == 0
			})
			eventually(t, "start returned the deleted-while-starting error", func() bool {
				return strings.Contains(w.env.Logs.String(), "the runner was deleted while it started")
			})
			calls := w.gh.Calls("delete_runner")
			if !retry && calls != 1 {
				t.Fatalf("GitHub runner deletion calls = %d, want 1", calls)
			}
			stays(t, "settled cleanup and no runner program", func() bool {
				return w.gh.Calls("delete_runner") == calls && w.os.Calls("WriteFile") == 0 && w.os.Calls("Exec") == 1
			})
		})
	}
}

func waitForLateJITGate(t *testing.T, entered <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}
