// SPDX-License-Identifier: FSL-1.1-ALv2

package control

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/lino-api/internal/assistant"
	"github.com/delinoio/mono/servers/lino-api/internal/memory"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type leaseKey struct{}
type claim struct{ owner, lease string }

func (s store) claim(ctx context.Context) (claim, error) {
	id, err := uuidv7.NewString()
	if err != nil {
		return claim{}, err
	}
	c := claim{lease: id}
	err = s.pool.QueryRow(ctx, `UPDATE assistants SET lease_id=$1,lease_until=statement_timestamp()+interval '1 minute'
  WHERE owner_id=(SELECT owner_id FROM assistants
    WHERE next_wake<=statement_timestamp() AND (lease_until IS NULL OR lease_until<=statement_timestamp())
    ORDER BY next_wake,owner_id LIMIT 1 FOR UPDATE SKIP LOCKED)
  RETURNING owner_id`, id).Scan(&c.owner)
	return c, err
}

func (s store) release(ctx context.Context, c claim, failed bool) error {
	// Preserve a wake time that a concurrent user action queued during the tick.
	// A failed tick must not starve later owners in a tight retry loop.
	_, err := s.pool.Exec(ctx, `UPDATE assistants SET lease_id=NULL,lease_until=NULL,
  next_wake=CASE WHEN $3 AND next_wake<statement_timestamp() THEN statement_timestamp()+interval '5 seconds' ELSE next_wake END
  WHERE owner_id=$1 AND lease_id=$2`, c.owner, c.lease, failed)
	return err
}

func (s store) workerUpdate(ctx context.Context, owner string, fn func(*assistant.State, assistant.Documents) error) error {
	return s.change(ctx, owner, func(tx pgx.Tx, state *assistant.State) error {
		return fn(state, memory.InTx(tx))
	})
}

// Run schedules due owners without keeping a pool connection during model
// work. The per-tick deadline leaves time for cleanup before the lease expires.
func Run(ctx context.Context, pool *pgxpool.Pool, endpoint string, token func(context.Context) (string, error)) {
	s := store{pool: pool}
	w := assistant.Worker{Update: s.workerUpdate, Memory: memory.New(pool), Endpoint: endpoint, Token: token,
		HTTPClient: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	var group sync.WaitGroup
	defer group.Wait()
	slots := make(chan struct{}, 8)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		for range cap(slots) - len(slots) {
			c, err := s.claim(ctx)
			if err != nil {
				if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
					slog.ErrorContext(ctx, "lino_claim_failed")
				}
				break
			}
			slots <- struct{}{}
			group.Go(func() {
				defer func() { <-slots }()
				work, cancel := context.WithTimeout(context.WithValue(ctx, leaseKey{}, c.lease), 45*time.Second)
				defer cancel()
				err := w.Tick(work, c.owner)
				if err != nil && ctx.Err() == nil {
					slog.WarnContext(ctx, "lino_tick_failed", "lease_id", c.lease)
				}
				finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer stop()
				if s.release(finish, c, err != nil) != nil {
					slog.ErrorContext(ctx, "lino_release_failed", "lease_id", c.lease)
				}
			})
		}
	}
}
