// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// The hook tests call RPCs and run queries directly, after the fixture setup
// budget ended. The Env clients have no HTTP timeout, so an unbounded call
// would block until the package test deadline and skip the registered fixture
// cleanup. These helpers give each operation its own deadline, honor a
// shorter parent deadline and name the operation in every diagnostic.

// hookQuerier is the query surface that the pool and a transaction share.
type hookQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// boundedRPC runs call under a context that expires after limit or at the
// parent deadline, whichever is first. A deadline error names rpc.
func boundedRPC(parent context.Context, limit time.Duration, rpc string, call func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	err := call(ctx)
	if err != nil && ctx.Err() != nil {
		return fmt.Errorf("%s did not finish before its deadline: %w", rpc, err)
	}
	return err
}

// boundedCount runs a query that returns one integer under the same bound as
// boundedRPC. Its error names query.
func boundedCount(parent context.Context, limit time.Duration, q hookQuerier, query, sql string, args ...any) (int, error) {
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	var n int
	if err := q.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("%s: %w", query, err)
	}
	return n, nil
}

// organizationGone reports whether the organization row is already deleted
// for the session behind q. The AfterCommit callback context drops request
// cancellation and deadlines, so the query carries its own bound.
func organizationGone(ctx context.Context, limit time.Duration, q hookQuerier, orgID string) (bool, error) {
	n, err := boundedCount(ctx, limit, q, "check organization visibility after commit",
		"SELECT count(*) FROM organizations WHERE organization_id = $1", orgID)
	return n == 0, err
}

// rpcCall calls one unary RPC of a Connect client under the bound of h.
func rpcCall[Req, Resp any](h hookSteps, rpc string, call func(context.Context, *connect.Request[Req]) (*connect.Response[Resp], error), req *Req) error {
	return boundedRPC(h.parent, h.limit, rpc, func(ctx context.Context) error {
		_, err := call(ctx, connect.NewRequest(req))
		return err
	})
}

// hookSteps bounds the direct RPCs and queries of one hook test.
type hookSteps struct {
	t      *testing.T
	parent context.Context
	limit  time.Duration
}

func newHookSteps(t *testing.T) hookSteps {
	t.Helper()
	return hookSteps{t: t, parent: t.Context(), limit: testenv.FixtureRPCTimeout()}
}

// count runs a count query and fails the test with the query name when the
// query or its scan fails.
func (h hookSteps) count(q hookQuerier, query, sql string, args ...any) int {
	h.t.Helper()
	n, err := boundedCount(h.parent, h.limit, q, query, sql, args...)
	if err != nil {
		h.t.Fatal(err)
	}
	return n
}

// boundedTestContext returns a context that ends after the fixture budget or
// when the test ends.
func boundedTestContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(t.Context(), testenv.FixtureRPCTimeout())
}

// stalledHandler never answers until the request context ends or release is
// closed.
func stalledHandler(release <-chan struct{}) http.Handler {
	return http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
}

// stalledQuerier returns rows whose Scan waits until the query context ends.
type stalledQuerier struct{}

func (stalledQuerier) QueryRow(ctx context.Context, _ string, _ ...any) pgx.Row {
	return stalledRow{ctx: ctx}
}

type stalledRow struct{ ctx context.Context }

func (r stalledRow) Scan(...any) error {
	<-r.ctx.Done()
	return r.ctx.Err()
}

// requireStallReported checks that err names the stalled operation, wraps a
// deadline error and arrived before the package watchdog.
func requireStallReported(t *testing.T, err error, operation string, started time.Time) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s returned no error", operation)
	}
	if !strings.Contains(err.Error(), operation) {
		t.Fatalf("diagnostic %q does not name %s", err, operation)
	}
	if !errors.Is(err, context.DeadlineExceeded) && connect.CodeOf(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("%s: %v is not a deadline error", operation, err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("%s took %v to report the stall", operation, elapsed)
	}
}

// TestBoundedRPCReportsStalledCall delays the response of a local server
// until the request context ends and checks that the caller reports the RPC
// well before the package watchdog, with a short budget and with a short
// parent deadline.
func TestBoundedRPCReportsStalledCall(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(stalledHandler(release))
	// The handler returns on the request context; closing release is the
	// independent release for a handler that the client never cancelled.
	t.Cleanup(func() { close(release); srv.Close() })
	client := sandrunv1connect.NewMemberServiceClient(srv.Client(), srv.URL)
	call := func(parent context.Context, limit time.Duration) error {
		return boundedRPC(parent, limit, "RemoveMember", func(ctx context.Context) error {
			_, err := client.RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: "org", UserId: "user"}))
			return err
		})
	}

	started := time.Now()
	requireStallReported(t, call(t.Context(), 100*time.Millisecond), "RemoveMember", started)

	// A shorter parent deadline stays effective under a long budget.
	parent, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	started = time.Now()
	requireStallReported(t, call(parent, testenv.FixtureRPCTimeout()), "RemoveMember", started)
}

// TestBoundedCountReportsStalledQuery checks that a query that waits for its
// context ends with the query name, and that the visibility probe applies its
// own bound under a callback context without a deadline.
func TestBoundedCountReportsStalledQuery(t *testing.T) {
	started := time.Now()
	_, err := boundedCount(t.Context(), 100*time.Millisecond, stalledQuerier{}, "count memberships", "SELECT 1")
	requireStallReported(t, err, "count memberships", started)

	// The AfterCommit context drops request deadlines.
	started = time.Now()
	_, err = organizationGone(context.WithoutCancel(t.Context()), 100*time.Millisecond, stalledQuerier{}, "org")
	requireStallReported(t, err, "check organization visibility after commit", started)
}

// TestBoundedCountReportsLockedQuery blocks a postcondition query behind a
// table lock in the disposable test database and checks that the scan error
// names the check. The lock is released when the test ends, after the query
// has failed.
func TestBoundedCountReportsLockedQuery(t *testing.T) {
	env := testenv.New(t)
	ctx := t.Context()
	if _, err := env.DB.Pool.Exec(ctx, "CREATE TABLE hook_locked_rows (n int)"); err != nil {
		t.Fatal(err)
	}
	tx, err := env.DB.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The test context ended before cleanups run.
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(rollbackCtx)
	})
	if _, err := tx.Exec(ctx, "LOCK TABLE hook_locked_rows IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	_, err = boundedCount(ctx, 200*time.Millisecond, env.DB.Pool, "count locked rows", "SELECT count(*) FROM hook_locked_rows")
	requireStallReported(t, err, "count locked rows", started)
}
