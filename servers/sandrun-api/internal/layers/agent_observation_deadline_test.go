// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// These tests are negative controls for the database observations of the agent
// fixtures. A stalled checkout or SQL statement must end the wait at its
// deadline with the name of the condition, and the fixture must release what
// it holds with its own cleanup deadline.

// observationStallBudget is the short observation budget of the stall tests.
const observationStallBudget = 300 * time.Millisecond

// observationStallLimit is how late a bounded wait may return. A wait that
// ignores its context returns only at the test end, long after this limit.
const observationStallLimit = 5 * time.Second

// requireBoundedTimeout checks that a stalled wait returned an error that names
// what and that it returned by the stall limit after start.
func requireBoundedTimeout(t *testing.T, err error, what string, start time.Time) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "timed out waiting for "+what) {
		t.Fatalf("stalled observation error = %v, want a timeout that names %q", err, what)
	}
	if elapsed := time.Since(start); elapsed > observationStallLimit {
		t.Fatalf("stalled observation returned after %v, want it near %v", elapsed, observationStallBudget)
	}
}

// onlyConnectionPool returns a pool of one connection on the database of env
// and holds that connection until the test cleanup. The test cleanup releases
// the holder before it closes the pool.
func onlyConnectionPool(t *testing.T, env *testenv.Env) *pgxpool.Pool {
	t.Helper()
	cfg := env.DB.Pool.Config()
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Release)
	return pool
}

func TestPendingAdmissionObservationDeadline(t *testing.T) {
	t.Parallel()
	const what = "the renewal to settle"
	t.Run("held connection", func(t *testing.T) {
		t.Parallel()
		env := testenv.New(t)
		pool := onlyConnectionPool(t, env)
		start := time.Now()
		err := waitObserved(observationStallBudget, what, noPendingAdmission(pool, api.NewID()))
		requireBoundedTimeout(t, err, what, start)
	})
	t.Run("blocked statement", func(t *testing.T) {
		t.Parallel()
		env := testenv.New(t)
		// The lock holder runs on its own connection and rolls back with its
		// own deadline, so the blocked read cannot keep the lock.
		holdTxOutsidePool(t, env, "LOCK TABLE pending_agent_claims IN ACCESS EXCLUSIVE MODE")
		start := time.Now()
		err := waitObserved(observationStallBudget, what, noPendingAdmission(env.DB.Pool, api.NewID()))
		requireBoundedTimeout(t, err, what, start)
	})
	t.Run("settled marker", func(t *testing.T) {
		t.Parallel()
		env := testenv.New(t)
		if err := waitObserved(observationStallBudget, what, noPendingAdmission(env.DB.Pool, api.NewID())); err != nil {
			t.Fatalf("observation without a marker: %v", err)
		}
	})
}

func TestClaimObservationDeadline(t *testing.T) {
	t.Parallel()
	const what = "the canceled request's claim to be released"
	w := newAgentWorld(t, layers.Options{})
	holdTxOutsidePool(t, w.env, "LOCK TABLE agent_claims IN ACCESS EXCLUSIVE MODE")
	start := time.Now()
	err := waitObserved(observationStallBudget, what, claimObservation(w.l.Agents, api.NewID(), func(*agent.Claim) bool { return true }))
	requireBoundedTimeout(t, err, what, start)
}
