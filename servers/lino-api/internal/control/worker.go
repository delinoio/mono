// SPDX-License-Identifier: FSL-1.1-ALv2

package control

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/lino-api/internal/assistant"
	"github.com/delinoio/mono/servers/lino-api/internal/db"
	"github.com/delinoio/mono/servers/lino-api/internal/memory"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type leaseKey struct{}
type claim struct{ owner, lease string }

type workerStage string

const (
	workerClaim   workerStage = "claim"
	workerTick    workerStage = "tick"
	workerRelease workerStage = "release"
)

type workerErrorClass string

const (
	workerErrorDatabase    workerErrorClass = "database"
	workerErrorConnect     workerErrorClass = "connect"
	workerErrorDeadline    workerErrorClass = "deadline"
	workerErrorCanceled    workerErrorClass = "canceled"
	workerErrorStateDecode workerErrorClass = "state_decode"
	workerErrorOther       workerErrorClass = "other"
)

var sqlstatePattern = regexp.MustCompile(`^[0-9A-Z]{5}$`)

func classifyWorkerError(err error) (workerErrorClass, slog.Attr) {
	if pg, ok := errors.AsType[*pgconn.PgError](err); ok {
		if sqlstatePattern.MatchString(pg.Code) {
			return workerErrorDatabase, slog.String("sqlstate", pg.Code)
		}
		return workerErrorDatabase, slog.Attr{}
	}
	if rpc, ok := errors.AsType[*connect.Error](err); ok {
		return workerErrorConnect, slog.String("connect_code", rpc.Code().String())
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return workerErrorDeadline, slog.Attr{}
	}
	if errors.Is(err, context.Canceled) {
		return workerErrorCanceled, slog.Attr{}
	}
	if _, ok := errors.AsType[stateDecodeError](err); ok {
		return workerErrorStateDecode, slog.Attr{}
	}
	if _, ok := errors.AsType[db.OperationError](err); ok {
		return workerErrorDatabase, slog.Attr{}
	}
	if _, ok := errors.AsType[*pgconn.ConnectError](err); ok || errors.Is(err, pgx.ErrNoRows) || errors.Is(err, pgx.ErrTxCommitRollback) {
		return workerErrorDatabase, slog.Attr{}
	}
	return workerErrorOther, slog.Attr{}
}

func logWorkerFailure(ctx context.Context, level slog.Level, event string, stage workerStage, lease string, err error) {
	class, code := classifyWorkerError(err)
	attrs := []slog.Attr{slog.String("stage", string(stage)), slog.String("error_class", string(class))}
	if lease != "" {
		attrs = append(attrs, slog.String("lease_id", lease))
	}
	// Persisted state can be malformed. Only log a valid generated ID.
	if id := assistant.FailedTurnID(err); uuidv7.Valid(id) {
		attrs = append(attrs, slog.String("turn_id", id))
	}
	if code.Key != "" {
		attrs = append(attrs, code)
	}
	slog.LogAttrs(ctx, level, event, attrs...)
}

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
	return c, db.WrapError(err)
}

func (s store) release(ctx context.Context, c claim, failed bool) error {
	// Preserve a wake time that a concurrent user action queued during the tick.
	// A failed tick must not starve later owners in a tight retry loop.
	_, err := s.pool.Exec(ctx, `UPDATE assistants SET lease_id=NULL,lease_until=NULL,
  next_wake=CASE WHEN $3 AND next_wake<statement_timestamp() THEN statement_timestamp()+interval '5 seconds' ELSE next_wake END
  WHERE owner_id=$1 AND lease_id=$2`, c.owner, c.lease, failed)
	return db.WrapError(err)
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
					logWorkerFailure(ctx, slog.LevelError, "lino_claim_failed", workerClaim, "", err)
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
					logWorkerFailure(ctx, slog.LevelWarn, "lino_tick_failed", workerTick, c.lease, err)
				}
				finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer stop()
				if releaseErr := s.release(finish, c, err != nil); releaseErr != nil {
					logWorkerFailure(ctx, slog.LevelError, "lino_release_failed", workerRelease, c.lease, releaseErr)
				}
			})
		}
	}
}
