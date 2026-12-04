// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

func TestConcurrentRequestDedupWithRepeatableReadDefault(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	profileID := w.createProfile(t, devProfileProto("dedup", 0, 0))
	w.env.Stop()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cfg := w.env.DB.Pool.Config()
	// The first admission holds its connection while the second one must
	// reach PostgreSQL, so the private pool needs two connections even when
	// the fixture URL sets pool_max_conns=1.
	cfg.MaxConns = max(cfg.MaxConns, 2)
	cfg.ConnConfig.RuntimeParams["default_transaction_isolation"] = "repeatable read"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	database := &db.DB{Pool: pool}

	p, err := w.l.Profiles.Get(ctx, pool, w.org.ID, profileID)
	if err != nil {
		t.Fatal(err)
	}
	admit := func(tx pgx.Tx) (*work.Request, bool, error) {
		if err := api.LockOrganizationShare(ctx, tx, w.org.ID); err != nil {
			return nil, false, err
		}
		if err := profile.LockShare(ctx, tx, w.org.ID, profileID); err != nil {
			return nil, false, err
		}
		return w.l.Engine.CreateRequest(ctx, tx, work.NewRequest{
			Profile: p, Source: work.SourceDevSession, SourceKey: "same-request", OwnerUserID: w.org.Owner,
		})
	}

	type admission struct {
		id      string
		created bool
		err     error
	}
	second := make(chan admission, 1)
	var firstID string
	var sessionDefault, isolation string
	if err := database.InTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SHOW default_transaction_isolation").Scan(&sessionDefault); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "SHOW transaction_isolation").Scan(&isolation); err != nil {
			return err
		}
		first, created, err := admit(tx)
		if err != nil {
			return err
		}
		if !created {
			t.Error("first admission did not create a request")
		}
		firstID = first.ID

		go func() {
			var result admission
			result.err = database.InTx(ctx, func(tx pgx.Tx) error {
				request, created, err := admit(tx)
				if err == nil {
					result.id, result.created = request.ID, created
				}
				return err
			})
			second <- result
		}()

		// Wait for PostgreSQL to confirm the second insert is blocked by
		// the first transaction. Only then let the first transaction commit.
		eventually(t, "second admission to wait on the first insert", func() bool {
			var blocked bool
			err := w.env.DB.Pool.QueryRow(ctx, `
				SELECT EXISTS (SELECT 1 FROM pg_stat_activity
				  WHERE datname = current_database()
				    AND query LIKE 'INSERT INTO requests%'
				    AND $1 = ANY(pg_blocking_pids(pid)))`,
				int32(tx.Conn().PgConn().PID())).Scan(&blocked)
			if err != nil {
				t.Fatal(err)
			}
			return blocked
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-second:
		if result.err != nil {
			t.Fatalf("second admission: %v", result.err)
		}
		if result.created || result.id != firstID {
			t.Fatalf("second admission returned (%q, %t), want (%q, false)", result.id, result.created, firstID)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if sessionDefault != "repeatable read" || isolation != "read committed" {
		t.Fatalf("session default = %q, transaction isolation = %q", sessionDefault, isolation)
	}
	t.Log("second insert waited for the first commit and returned the same request ID")
}
