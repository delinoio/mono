// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestRacePoolCapacityDiagnostic checks that a fixture URL with too few pool
// connections reports the unmet requirement before a test stages a wait that
// the pool could never reach. The pool is lazy, so no database is needed.
func TestRacePoolCapacityDiagnostic(t *testing.T) {
	t.Parallel()
	newPool := func(t *testing.T, maxConns string) *pgxpool.Pool {
		t.Helper()
		config, err := pgxpool.ParseConfig("postgres://fixture@127.0.0.1:1/fixture?pool_max_conns=" + maxConns)
		if err != nil {
			t.Fatal("parse fixture pool configuration")
		}
		pool, err := pgxpool.NewWithConfig(t.Context(), config)
		if err != nil {
			t.Fatal("create lazy fixture pool")
		}
		t.Cleanup(pool.Close)
		return pool
	}

	if err := racePoolCapacityError(newPool(t, "1"), 2); err == nil {
		t.Fatal("a one-connection pool satisfied a two-connection fixture")
	} else if msg := err.Error(); !strings.Contains(msg, "pool_max_conns = 1") || !strings.Contains(msg, "at least 2") {
		t.Fatalf("capacity diagnostic %q does not name the configured and required connections", msg)
	}
	for _, maxConns := range []string{"2", "4"} {
		if err := racePoolCapacityError(newPool(t, maxConns), 2); err != nil {
			t.Fatalf("pool_max_conns=%s reported %v, want no diagnostic", maxConns, err)
		}
	}
	requireRacePoolCapacity(t, newPool(t, "2"), 2)
}
