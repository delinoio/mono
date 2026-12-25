// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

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
