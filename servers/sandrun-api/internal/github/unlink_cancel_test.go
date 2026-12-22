// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

const (
	unlinkMarkerStatement = "UPDATE github_runners SET registration_removed = true WHERE runner_id"
	unlinkCommitStatement = "commit"
)

// unlinkCallerEnder ends the caller of an unlink RPC just before the server
// sends a chosen statement of a retirement transaction, and holds the
// statement until the server has seen the end of the request. It then lets
// pgx run the statement with whatever context the server passed.
type unlinkCallerEnder struct {
	mu sync.Mutex
	// statement is empty while the tracer is not armed.
	statement string
	end       func()
	// request is the context of the unlink request, and conn is the connection
	// of its retirement transaction.
	request context.Context
	conn    *pgx.Conn
	fired   bool
}

func (e *unlinkCallerEnder) arm(statement string, end func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.statement, e.end = statement, end
}

func (e *unlinkCallerEnder) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	e.mu.Lock()
	// The first locked retirement identifies the request and its connection.
	if e.statement != "" && e.conn == nil && strings.Contains(data.SQL, "FOR UPDATE OF r, g") {
		e.request, e.conn = ctx, conn
	}
	fire := e.statement != "" && !e.fired && conn == e.conn && strings.HasPrefix(data.SQL, e.statement)
	e.fired = e.fired || fire
	request, end := e.request, e.end
	e.mu.Unlock()
	if fire {
		end()
		select {
		case <-request.Done():
		case <-time.After(30 * time.Second):
		}
	}
	return ctx
}

func (e *unlinkCallerEnder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (e *unlinkCallerEnder) hasFired() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.fired
}

// unlinkEndedCaller runs one unlink whose caller ends at the armed point, and
// waits until the server finishes the request.
func unlinkEndedCaller(t *testing.T, w *ghWorld, installationID string, deadline bool, arm func(end func())) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	end, want := context.CancelFunc(cancel), connect.CodeCanceled
	if deadline {
		// The deadline reaches the server with the request. The armed point
		// only waits for it.
		ctx, cancel = context.WithTimeout(t.Context(), 5*time.Second)
		end, want = func() {}, connect.CodeDeadlineExceeded
	}
	defer cancel()
	arm(end)
	_, err := w.env.User(w.org.Admin).GitHub.UnlinkGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.UnlinkGitHubInstallationRequest{
		OrganizationId: w.org.ID, InstallationId: installationID,
	}))
	wantCode(t, "unlink with an ended caller", err, want)
	eventually(t, "the server to finish the unlink", func() bool {
		return w.env.InFlightRequests("/UnlinkGitHubInstallation") == 0
	})
}

func removalMarker(t *testing.T, w *ghWorld, runnerID string) bool {
	t.Helper()
	var removed bool
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT registration_removed FROM github_runners WHERE runner_id = $1", runnerID).
		Scan(&removed); err != nil {
		t.Fatal(err)
	}
	return removed
}

// TestUnlinkKeepsConfirmedRemovalAfterCallerEnds checks that a removal GitHub
// confirmed is recorded although the RPC ends at the marker write or at its
// COMMIT, so the next dispatch pass replaces the runner without another unlink.
func TestUnlinkKeepsConfirmedRemovalAfterCallerEnds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		statement string
		deadline  bool
	}{
		{name: "canceled at the marker write", statement: unlinkMarkerStatement},
		{name: "canceled at the commit", statement: unlinkCommitStatement},
		{name: "expired at the marker write", statement: unlinkMarkerStatement, deadline: true},
		{name: "expired at the commit", statement: unlinkCommitStatement, deadline: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ender := &unlinkCallerEnder{}
			w, installationID, first, second := unlinkWorld(t, false, testenv.WithQueryTracer(t, ender))
			unlinkEndedCaller(t, w, installationID, tc.deadline, func(end func()) { ender.arm(tc.statement, end) })
			if !ender.hasFired() {
				t.Fatal("the unlink did not reach the armed statement")
			}

			if !removalMarker(t, w, first.GetRunnerId()) || removalMarker(t, w, second.GetRunnerId()) {
				t.Fatal("want a removal marker for the confirmed removal only")
			}
			if _, ok := w.gh.RunnerByName("sandrun-" + first.GetRunnerId()); ok || w.gh.Calls("delete_runner") != 1 {
				t.Fatal("GitHub did not confirm exactly the first removal")
			}
			if !installationPresent(t, w, installationID) ||
				w.runner(t, first.GetRunnerId()).GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
				t.Fatal("the ended unlink removed the link or retired the runner")
			}
			w.l.Engine.Pass(t.Context(), w.org.ID)
			if got := len(w.runners(t)); got != 3 || w.os.Active(w.osOrg) != 3 {
				t.Fatalf("dispatch pass left %d stored runners and %d active sandboxes, want 3 and 3 (one replacement)", got, w.os.Active(w.osOrg))
			}
		})
	}
}

// TestUnlinkKeepsPendingDeletingRemovalAfterCallerEnds checks the same for the
// registration of a DELETING runner that unlink settles first.
func TestUnlinkKeepsPendingDeletingRemovalAfterCallerEnds(t *testing.T) {
	t.Parallel()
	ender := &unlinkCallerEnder{}
	w, installationID, first, second := unlinkWorld(t, false, testenv.WithQueryTracer(t, ender))
	// The reconciler would otherwise finish the deletion, and remove the
	// registration, before unlink settles it.
	w.stopReconciler()
	if _, err := w.env.DB.Pool.Exec(t.Context(), "UPDATE runners SET state = $1, end_reason = $2 WHERE runner_id = $3",
		int16(sandrunv1.RunnerState_RUNNER_STATE_DELETING), int16(sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER), second.GetRunnerId()); err != nil {
		t.Fatal(err)
	}
	unlinkEndedCaller(t, w, installationID, false, func(end func()) { ender.arm(unlinkMarkerStatement, end) })
	if !removalMarker(t, w, second.GetRunnerId()) || removalMarker(t, w, first.GetRunnerId()) {
		t.Fatal("want a removal marker for the DELETING runner only")
	}
	if !installationPresent(t, w, installationID) {
		t.Fatal("the ended unlink removed the link")
	}
}

// TestUnlinkRecordsNoUnconfirmedRemovalAfterCallerEnds checks the controls: a
// DELETE that GitHub refused, or whose answer the ended caller abandoned,
// records no removal marker.
func TestUnlinkRecordsNoUnconfirmedRemovalAfterCallerEnds(t *testing.T) {
	t.Parallel()
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		ender := &unlinkCallerEnder{}
		w, installationID, first, _ := unlinkWorld(t, false, testenv.WithQueryTracer(t, ender))
		w.gh.Update(func() {
			w.gh.DeleteGate = func(int64) { w.gh.SetBusy("sandrun-"+first.GetRunnerId(), true) }
		})
		unlinkEndedCaller(t, w, installationID, false, func(end func()) { ender.arm(unlinkCommitStatement, end) })
		if !ender.hasFired() || removalMarker(t, w, first.GetRunnerId()) {
			t.Fatal("a refused DELETE recorded a removal marker")
		}
		if _, ok := w.gh.RunnerByName("sandrun-" + first.GetRunnerId()); !ok {
			t.Fatal("GitHub did not keep the refused registration")
		}
	})
	t.Run("unconfirmed", func(t *testing.T) {
		t.Parallel()
		w, installationID, first, _ := unlinkWorld(t, false)
		unlinkEndedCaller(t, w, installationID, false, func(end func()) {
			w.gh.Update(func() {
				w.gh.DeleteRequestGate = func(ctx context.Context, _ int64) {
					end()
					<-ctx.Done()
				}
			})
		})
		if removalMarker(t, w, first.GetRunnerId()) {
			t.Fatal("an abandoned DELETE recorded a removal marker")
		}
		if _, ok := w.gh.RunnerByName("sandrun-" + first.GetRunnerId()); !ok {
			t.Fatal("GitHub did not keep the registration")
		}
		if w.gh.Calls("delete_runner") != 0 {
			t.Fatalf("GitHub served %d DELETE calls, want 0", w.gh.Calls("delete_runner"))
		}
	})
}
