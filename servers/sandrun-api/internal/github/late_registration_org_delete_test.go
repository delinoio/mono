// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"net/http"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// TestOrganizationDeletionKeepsLateRegistrationCleanup: an admitted JIT result
// can commit a retryable registration removal after organization teardown
// listed the terminal runners. The final transaction must keep the
// organization and the cleanup records, and a retry must finish the deletion
// after the registration is removed.
func TestOrganizationDeletionKeepsLateRegistrationCleanup(t *testing.T) {
	t.Parallel()
	// The gated JIT request keeps one application connection while the test
	// needs another.
	w := newGHWorld(t, worldOpts{}, testenv.WithPoolCapacityAtLeast(t, 2))
	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 0))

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

	// The surplus runner reaches DELETED while its JIT response is gated.
	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
	eventually(t, "surplus runner marked for deletion", func() bool {
		return w.runner(t, id).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETING
	})
	sandboxDeleted := make(chan struct{})
	go func() {
		defer close(sandboxDeleted)
		w.l.Engine.DeleteSandboxOf(t.Context(), w.org.ID, id)
	}()
	waitForLateJITGate(t, sandboxDeleted, "sandbox deletion to finish")
	eventually(t, "surplus runner deleted", func() bool {
		return w.runner(t, id).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
	})

	ctx := t.Context()
	pool := w.env.DB.Pool
	// A running request without a runner gives teardown a row to wait for:
	// its final transaction locks open requests after teardown read the
	// terminal runner list and before it checks the runners. No dispatcher
	// touches the row, and a KEY SHARE lock on it blocks only that lock.
	requestID := api.NewID()
	queuedAt := w.env.Clock.Now()
	if _, err := pool.Exec(ctx, `INSERT INTO requests (request_id, organization_id, runner_profile_id,
		kind, source, source_key, state, priority, queue_time, queue_deadline, start_time, create_time, update_time)
		VALUES ($1, $2, $3, $4, $5, $1::uuid::text, $6, $7, $8, $9, $8, $8, $8)`,
		requestID, w.org.ID, profileID, int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION), int16(work.SourceDevSession),
		int16(sandrunv1.RequestState_REQUEST_STATE_RUNNING), int16(sandrunv1.Priority_PRIORITY_NORMAL), queuedAt, queuedAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	conn := newGitHubLockFixtureConn(t, ctx, w, "request barrier")
	barrier, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rollbackGitHubTestBarrier(t, barrier)
	if _, err := barrier.Exec(ctx, "SELECT 1 FROM requests WHERE request_id = $1 FOR KEY SHARE", requestID); err != nil {
		t.Fatal(err)
	}
	barrierPID := barrier.Conn().PgConn().PID()

	deleteOrg := func() error {
		_, err := w.env.User(w.org.Owner).Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: w.org.ID}))
		return err
	}
	deleted := make(chan error, 1)
	go func() { deleted <- deleteOrg() }()
	observer := newGitHubLockObserver(t, ctx, w)
	// Match the statement of the final transaction that locks open requests.
	eventually(t, "final deletion transaction waiting for the request lock", func() bool {
		var waiting int
		err := observer.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))
			AND query LIKE '%FROM requests WHERE organization_id%ORDER BY request_id FOR UPDATE%'`, barrierPID).Scan(&waiting)
		return err == nil && waiting > 0
	})

	// Now the admitted JIT result commits a registration whose removal fails.
	w.gh.Update(func() {
		w.gh.JITGate = nil
		w.gh.FailDelete = http.StatusServiceUnavailable
	})
	releaseJIT()
	readCleanup := func() (githubID int64, pending, removed bool, err error) {
		err = pool.QueryRow(ctx, `SELECT COALESCE(g.github_runner_id, 0), r.sandbox_cleanup, g.registration_removed
			FROM runners r JOIN github_runners g USING (runner_id) WHERE r.runner_id = $1`, id).Scan(&githubID, &pending, &removed)
		return githubID, pending, removed, err
	}
	eventually(t, "late registration and cleanup mark committed", func() bool {
		githubID, pending, _, err := readCleanup()
		return err == nil && githubID != 0 && pending
	})
	if err := barrier.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-deleted:
		if connect.CodeOf(err) != connect.CodeUnavailable {
			t.Fatalf("organization deletion with a late registration cleanup = %v, want unavailable", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for the organization deletion")
	}
	githubID, pending, removed, err := readCleanup()
	if err != nil || githubID == 0 || !pending || removed {
		t.Fatalf("cleanup records after the failed deletion: id=%d pending=%t removed=%t err=%v", githubID, pending, removed, err)
	}
	var orgExists bool
	if err := pool.QueryRow(ctx, "SELECT EXISTS (SELECT FROM organizations WHERE organization_id = $1)", w.org.ID).Scan(&orgExists); err != nil || !orgExists {
		t.Fatalf("organization after the failed deletion: exists=%t err=%v", orgExists, err)
	}
	if reg, ok := w.gh.RunnerByName(runnerName); !ok || reg.ID != githubID {
		t.Fatalf("GitHub registration after the failed deletion = %+v (exists %t), want ID %d", reg, ok, githubID)
	}

	w.gh.Update(func() { w.gh.FailDelete = 0 })
	if err := deleteOrg(); err != nil {
		t.Fatalf("retry organization deletion: %v", err)
	}
	if err := pool.QueryRow(ctx, "SELECT EXISTS (SELECT FROM organizations WHERE organization_id = $1)", w.org.ID).Scan(&orgExists); err != nil || orgExists {
		t.Fatalf("organization after the retry: exists=%t err=%v", orgExists, err)
	}
	if _, ok := w.gh.RunnerByName(runnerName); ok {
		t.Fatal("GitHub registration remained after the organization deletion")
	}
}
