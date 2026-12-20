// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// newClosedPool returns a closed pool that never connects to PostgreSQL. It
// isolates the pool from the PostgreSQL service settings of the environment: a
// PGSERVICE name or service file could make the parse fail, and a pool_min_conns
// setting would start background connections. Because it calls t.Setenv, a test
// that uses it must not run in parallel.
func newClosedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return newClosedPoolTraced(t, nil)
}

// newClosedPoolTraced is newClosedPool with an optional connection tracer. A
// tracer that implements pgxpool.AcquireTracer observes each acquire attempt.
func newClosedPoolTraced(t *testing.T, tracer pgx.QueryTracer) *pgxpool.Pool {
	t.Helper()
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", filepath.Join(t.TempDir(), "absent-pg-service.conf"))
	config, err := pgxpool.ParseConfig("postgres://postgres@127.0.0.1/postgres?sslmode=disable&pool_min_conns=0")
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Tracer = tracer
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	return pool
}
