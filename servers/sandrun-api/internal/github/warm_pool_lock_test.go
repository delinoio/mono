// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"strings"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// TestWarmReservationRechecksInstallation covers a warm-fill pass that read
// its pools before the installation ended. The change that ends the pool holds
// the installation row lock, the pass waits for it in the reservation
// transaction, and the pass must then reserve no runner.
func TestWarmReservationRechecksInstallation(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"unlink", "suspend"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			w := newGHWorld(t, worldOpts{manualDispatch: true})
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			const githubID = 601
			w.link(t, githubID, "acme")
			w.createProfile(t, ghProfile("linux", 1))

			// The deactivating transaction holds the row, as unlink and the
			// suspension webhook do before they retire the idle runners.
			observer := newGitHubLockObserver(t, ctx, w)
			holder, err := newGitHubLockFixtureConn(t, ctx, w, "installation lock holder").Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer rollbackGitHubTestBarrier(t, holder)
			if _, err := holder.Exec(ctx, "SELECT 1 FROM github_installations WHERE github_installation_id = $1 FOR UPDATE", githubID); err != nil {
				t.Fatal(err)
			}

			passDone := make(chan struct{})
			go func() {
				defer close(passDone)
				w.l.Engine.Pass(ctx, w.org.ID)
			}()
			// Observe the wait on a dedicated connection: with a one-connection
			// application pool the reservation transaction occupies the only
			// pool connection, so a pool query could not run.
			_, query := waitForGitHubTestWaiter(t, ctx, observer, 0, holder.Conn().PgConn().PID(), "the warm reservation to wait for the installation lock")
			if !strings.Contains(query, "FROM github_installations") || !strings.Contains(query, "FOR SHARE") {
				t.Fatalf("the waiter is not the installation reservation read: %q", query)
			}

			if action == "unlink" {
				_, err = holder.Exec(ctx, "DELETE FROM github_installations WHERE github_installation_id = $1", githubID)
			} else {
				_, err = holder.Exec(ctx, "UPDATE github_installations SET state = $2 WHERE github_installation_id = $1", githubID,
					int16(sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_SUSPENDED))
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := holder.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			awaitUnlinkStep(t, "the warm pass", passDone)
			if got := w.runners(t); len(got) != 0 {
				t.Fatalf("a warm runner was reserved after the installation ended: %v", got)
			}
		})
	}
}

// TestWarmReservationBeforeUnlinkIsRetired covers the opposite order: a
// reservation that committed first is retired by the unlink clean-up.
func TestWarmReservationBeforeUnlinkIsRetired(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	const githubID = 602
	inst := w.link(t, githubID, "acme")
	w.createProfile(t, ghProfile("linux", 1))
	w.l.Engine.Pass(t.Context(), w.org.ID)
	runners := w.runners(t)
	if len(runners) != 1 {
		t.Fatalf("expected one warm runner, got %v", runners)
	}
	if err := w.unlink(t, inst.GetInstallationId()); err != nil {
		t.Fatal(err)
	}
	// The runner has no GitHub registration yet, so only its retirement shows.
	r := w.runner(t, runners[0].GetRunnerId())
	if state := r.GetState(); (state != sandrunv1.RunnerState_RUNNER_STATE_DELETING && state != sandrunv1.RunnerState_RUNNER_STATE_DELETED) ||
		r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP {
		t.Fatalf("runner did not retire with CLEAN_UP: %v", r)
	}
}
