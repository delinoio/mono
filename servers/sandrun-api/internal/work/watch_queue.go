// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/authz"
)

// Stream limits of WatchQueue (protos contract).
const (
	watchStreamsPerUser = 16
	watchKeepalive      = 25 * time.Second
	watchLifetime       = 13*time.Minute + 30*time.Second
	watchWriteGrace     = 15 * time.Second
	watchPoll           = time.Second
)

// WatchQueueTiming overrides stream intervals and the concurrency limit in tests.
// Zero fields use the production values.
type WatchQueueTiming struct {
	Keepalive, Lifetime, WriteGrace, Poll time.Duration
	StreamsPerUser                        int
	// Now is the clock that each event send compares with the rotation
	// deadline. The deadline itself and its timers stay on the wall clock.
	Now func() time.Time
}

type watchQueueRotationKey struct{}

type watchQueueSlotHoldKey struct{}

// watchQueueSlotHold carries the admission slot from WatchQueue to the HTTP
// wrapper. The user ID is known only after Authorize inside the handler, but
// Connect writes and flushes the final status after the handler returns, so
// the wrapper releases the slot once the whole response has finished.
type watchQueueSlotHold struct {
	mu      sync.Mutex
	release func()
}

func (h *watchQueueSlotHold) set(release func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.release = release
}

// done releases the held slot at most once.
func (h *watchQueueSlotHold) done() {
	h.mu.Lock()
	release := h.release
	h.release = nil
	h.mu.Unlock()
	if release != nil {
		release()
	}
}

var (
	errWatchQueueRotation   = errors.New("watch queue rotation")
	errWatchMembershipEnded = errors.New("watch queue membership ended")
)

func (h *Handler) withWatchQueueDeadline(next http.Handler, errorWriter *connect.ErrorWriter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		rotateAt := time.Now().Add(h.watch.Lifetime)
		// Connect writes and flushes the final status after WatchQueue returns.
		// Keep the write deadline active until the HTTP handler finishes.
		if err := http.NewResponseController(w).SetWriteDeadline(rotateAt.Add(h.watch.WriteGrace)); err != nil {
			_ = errorWriter.Write(w, req, h.e.svc.Internal(ctx, "set watch queue response write deadline", err))
			return
		}
		// Release the admission slot after the response completes, on a write
		// failure or on a panic, not when the WatchQueue method returns.
		hold := &watchQueueSlotHold{}
		defer hold.done()
		ctx = context.WithValue(ctx, watchQueueRotationKey{}, rotateAt)
		ctx = context.WithValue(ctx, watchQueueSlotHoldKey{}, hold)
		next.ServeHTTP(w, req.WithContext(ctx))
	})
}

// watchQueueSendErr returns why the rotation cutoff stops an event write at
// now, or nil when it does not. It compares now with the absolute rotation
// deadline because the context timer can deliver that deadline late. A caller
// cancellation keeps its own error; otherwise the result is
// errWatchQueueRotation.
func watchQueueSendErr(ctx context.Context, rotateAt, now time.Time) error {
	cause := context.Cause(ctx)
	switch {
	case errors.Is(cause, errWatchQueueRotation):
		return errWatchQueueRotation
	case now.Before(rotateAt):
		// sendWatchQueueEvent stops a canceled call.
		return nil
	case cause != nil:
		return ctx.Err()
	}
	return errWatchQueueRotation
}

// sendWatchQueueEvent starts one application write unless ctx is done. The
// pinned Connect version attempts the response write without checking the
// request context first, and the select in WatchQueue can pick a ready read
// result over ctx.Done(), so this is the only place that keeps a canceled
// stream from submitting another event.
func sendWatchQueueEvent(ctx context.Context, write func(*sandrunv1.WatchQueueResponse) error, msg *sandrunv1.WatchQueueResponse) error {
	// Observe cancellation once, then classify its cause. The rotation timer
	// can fire at any moment, so reading the cause first could see a live
	// context while ctx.Err() already reports the deadline, and the rotation
	// would then surface as a caller deadline instead of the OK rotation stop.
	if err := ctx.Err(); err != nil {
		if errors.Is(context.Cause(ctx), errWatchQueueRotation) {
			return errWatchQueueRotation
		}
		return err
	}
	return write(msg)
}

// WatchQueue streams every open request and runner, then snapshot_complete,
// then changes to either table, including transitions to terminal states.
func (h *Handler) WatchQueue(ctx context.Context, req *connect.Request[sandrunv1.WatchQueueRequest], stream *connect.ServerStream[sandrunv1.WatchQueueResponse]) error {
	s := h.e.svc
	rotateAt, ok := ctx.Value(watchQueueRotationKey{}).(time.Time)
	if !ok {
		return s.Internal(ctx, "get watch queue rotation deadline", http.ErrNotSupported)
	}
	ctx, cancel := context.WithDeadlineCause(ctx, rotateAt, errWatchQueueRotation)
	defer cancel()
	c, err := s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionRead)
	if err != nil {
		// A slow membership lookup can outlast the watch's own rotation
		// deadline. End that stream with OK, as a rotation after the snapshot
		// does, so the client reconnects. A caller deadline or cancellation
		// leaves the cause unset and keeps its status.
		if errors.Is(context.Cause(ctx), errWatchQueueRotation) &&
			(isCode(err, connect.CodeDeadlineExceeded) || isCode(err, connect.CodeCanceled)) {
			return nil
		}
		return err
	}
	ctx, stop := s.WatchGrant(ctx, c)
	defer stop()
	admitted, rejected := h.watchSlots.acquire(c.UserID, h.watch.StreamsPerUser, s.Now)
	if !admitted {
		if rejected > 0 {
			s.Logger.WarnContext(ctx, "watch_queue_stream_limit_reached",
				"user_id", c.UserID, "organization_id", c.OrganizationID,
				"limit", h.watch.StreamsPerUser, "rejected", rejected)
		}
		return connect.NewError(connect.CodeResourceExhausted, errors.New("too many open queue watches for this user"))
	}
	if hold, ok := ctx.Value(watchQueueSlotHoldKey{}).(*watchQueueSlotHold); ok {
		hold.set(func() { h.watchSlots.release(c.UserID) })
	} else {
		defer h.watchSlots.release(c.UserID)
	}
	membershipEnded := func() error {
		s.Logger.InfoContext(ctx, "watch_queue_membership_ended",
			slog.String("organization_id", c.OrganizationID), slog.String("membership_id", c.MembershipID))
		return api.ErrNotFound("organization")
	}
	// Track sent runners that can leave the direct view without a terminal
	// event: a CREATING runner without a sandbox whose row the dispatcher
	// removes when OwnSand rejects CreateSandbox for capacity, and an open
	// runner without a request that a delegated session binds.
	removable := map[string]*sandrunv1.Runner{}
	// send writes one application event. From the rotation deadline on it
	// refuses to start another write, so a batch that spans the deadline stops
	// between events. Any other canceled context returns its error, so a ready
	// read result cannot start a write such as snapshot_complete after the
	// caller left. A write that is already in progress finishes, or ends at the
	// HTTP write deadline.
	send := func(msg *sandrunv1.WatchQueueResponse) error {
		if err := watchQueueSendErr(ctx, rotateAt, h.watch.Now()); err != nil {
			return err
		}
		return sendWatchQueueEvent(ctx, stream.Send, msg)
	}
	// finish maps a rotation stop to OK so Connect writes the final status and
	// the client reconnects; every other error keeps its status.
	finish := func(err error) error {
		if errors.Is(err, errWatchQueueRotation) {
			return nil
		}
		return err
	}
	emit := func(batch watchBatch) error {
		for _, row := range batch.rows {
			if run := row.msg.GetRunner(); run != nil {
				creatingWithoutSandbox := run.GetState() == runCreating && run.GetOwnsandSandboxId() == ""
				unrequested := run.GetRequestId() == "" && !RunnerTerminal(run.GetState())
				if creatingWithoutSandbox || unrequested {
					removable[run.GetRunnerId()] = run
				} else {
					delete(removable, run.GetRunnerId())
				}
			}
			if err := send(row.msg); err != nil {
				return err
			}
		}
		// The stream has no removal event. Send a removed runner once more
		// as DELETED with CLEAN_UP so the client drops it.
		for _, id := range batch.removed {
			gone := proto.Clone(removable[id]).(*sandrunv1.Runner)
			gone.State, gone.EndReason, gone.EndedAt = runDeleted, sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP, prototime.Timestamp(s.NowUTC())
			delete(removable, id)
			if err := send(&sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_Runner{Runner: gone}}); err != nil {
				return err
			}
		}
		return nil
	}
	keepalive := time.NewTimer(h.watch.Keepalive)
	defer keepalive.Stop()
	// Every read, the initial snapshot and each later poll, runs in a reader
	// goroutine so that a slow database read cannot delay a due keepalive. At
	// most one read is in flight, so reads never overlap and the reader is the
	// only user of removable while it runs. Only this goroutine calls
	// stream.Send. The reader sends its result on a buffered channel, so it
	// never blocks after this function stops receiving.
	type readResult struct {
		batch watchBatch
		err   error
	}
	readCtx, cancelRead := context.WithCancel(ctx)
	var reader sync.WaitGroup
	defer func() {
		cancelRead()
		reader.Wait()
	}()
	results := make(chan readResult, 1)
	reading := false
	startRead := func(checkpoint string) {
		reading = true
		reader.Add(1)
		go func() {
			defer reader.Done()
			batch, err := h.readWatchBatch(readCtx, c.OrganizationID, c.MembershipID, checkpoint, removable)
			results <- readResult{batch, err}
		}()
	}
	resetKeepalive := func() {
		if !keepalive.Stop() {
			select {
			case <-keepalive.C:
			default:
			}
		}
		keepalive.Reset(h.watch.Keepalive)
	}
	// The initial snapshot is the first read, with an empty checkpoint. Polls
	// start only after its rows and snapshot_complete went out, so no
	// incremental event can precede snapshot_complete. A keepalive may precede
	// the snapshot rows.
	snapshotDone := false
	checkpoint := ""
	startRead(checkpoint)
	ticker := time.NewTicker(h.watch.Poll)
	defer ticker.Stop()
	// A nil channel never fires, which keeps polls off until the snapshot is
	// complete.
	var tick <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			if errors.Is(context.Cause(ctx), errWatchQueueRotation) {
				// The stream ends before 14 minutes with an OK status; the
				// client reconnects.
				return nil
			}
			return ctx.Err()
		case <-tick:
			if !reading {
				startRead(checkpoint)
			}
		case <-keepalive.C:
			if err := send(&sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_Keepalive{Keepalive: &sandrunv1.WatchQueueKeepalive{}}}); err != nil {
				return finish(err)
			}
			keepalive.Reset(h.watch.Keepalive)
		case result := <-results:
			reading = false
			if result.err != nil {
				if errors.Is(result.err, errWatchMembershipEnded) {
					return membershipEnded()
				}
				if ctx.Err() != nil {
					continue
				}
				return s.Internal(ctx, "watch queue", result.err)
			}
			if err := emit(result.batch); err != nil {
				return finish(err)
			}
			checkpoint = result.batch.snapshot
			if !snapshotDone {
				if err := send(&sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_SnapshotComplete{SnapshotComplete: &sandrunv1.WatchQueueSnapshotComplete{}}}); err != nil {
					return finish(err)
				}
				snapshotDone = true
				tick = ticker.C
				ticker.Reset(h.watch.Poll)
				resetKeepalive()
			} else if len(result.batch.rows) > 0 || len(result.batch.removed) > 0 {
				// Any event counts as a heartbeat; restart the keepalive window.
				resetKeepalive()
			}
		}
	}
}

type watchRow struct {
	seq int64
	msg *sandrunv1.WatchQueueResponse
}

type watchBatch struct {
	snapshot string
	rows     []watchRow
	removed  []string
}

// The current read only returns visible row versions. A version is new to the
// stream if its writer was in progress or its transaction ID was at or above
// the previous snapshot's upper bound. Both predicates can use the same index.
const watchChangedCondition = `watch_xact_id IS NOT NULL AND (
	watch_xact_id >= pg_snapshot_xmax($2::text::pg_snapshot)
	OR watch_xact_id = ANY(ARRAY(SELECT pg_snapshot_xip($2::text::pg_snapshot)))
)`

func (h *Handler) readWatchBatch(ctx context.Context, orgID, membershipID, checkpoint string, removable map[string]*sandrunv1.Runner) (watchBatch, error) {
	s := h.e.svc
	tx, err := s.DB.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return watchBatch{}, err
	}
	defer tx.Rollback(ctx)

	// Check the original membership in the snapshot that supplies the events.
	var present int
	if err := tx.QueryRow(ctx, "SELECT 1 FROM memberships WHERE membership_id = $1 AND organization_id = $2", membershipID, orgID).Scan(&present); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return watchBatch{}, errWatchMembershipEnded
		}
		return watchBatch{}, err
	}

	var batch watchBatch
	if err := tx.QueryRow(ctx, "SELECT pg_current_snapshot()::text").Scan(&batch.snapshot); err != nil {
		return watchBatch{}, err
	}
	cond := watchChangedCondition
	reqArgs, runArgs := []any{orgID, checkpoint}, []any{orgID, checkpoint}
	if checkpoint == "" {
		cond = "state = ANY($2)"
		reqArgs, runArgs = []any{orgID, openRequestStates}, []any{orgID, openRunnerStates}
	}
	rows, err := tx.Query(ctx, "SELECT "+requestColumns+" FROM requests WHERE organization_id = $1 AND session_client='' AND "+cond, reqArgs...)
	if err != nil {
		return watchBatch{}, err
	}
	var reqs []*sandrunv1.Request
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			rows.Close()
			return watchBatch{}, err
		}
		request := r.Proto()
		reqs = append(reqs, request)
		batch.rows = append(batch.rows, watchRow{seq: r.ChangeSeq, msg: &sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_Request{Request: request}}})
	}
	if err := rows.Err(); err != nil {
		return watchBatch{}, err
	}
	rows, err = tx.Query(ctx, "SELECT "+runnerColumns+" FROM runners WHERE organization_id = $1 AND "+directRunnerVisibility+" AND "+cond, runArgs...)
	if err != nil {
		return watchBatch{}, err
	}
	batch.rows, err = pgx.AppendRows(batch.rows, rows, func(row pgx.CollectableRow) (watchRow, error) {
		r, err := scanRunner(row)
		if err != nil {
			return watchRow{}, err
		}
		return watchRow{seq: r.ChangeSeq, msg: &sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_Runner{Runner: r.Proto()}}}, nil
	})
	if err != nil {
		return watchBatch{}, err
	}

	if len(removable) > 0 {
		ids := make([]string, 0, len(removable))
		for id := range removable {
			ids = append(ids, id)
		}
		// A tracked runner is removed when its row is gone or no longer
		// matches the direct view, as when a delegated session binds it.
		rows, err := tx.Query(ctx, `SELECT id::text FROM unnest($2::uuid[]) AS candidate(id)
			WHERE NOT EXISTS (SELECT 1 FROM runners WHERE organization_id = $1 AND runner_id = candidate.id AND `+directRunnerVisibility+`)`, orgID, ids)
		if err != nil {
			return watchBatch{}, err
		}
		batch.removed, err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return watchBatch{}, err
		}
	}
	// Read the job details in the snapshot that supplied the requests: a
	// teardown that commits between two snapshots would otherwise look like a
	// successful lookup that found no details. A lookup error discards the
	// whole batch (the deferred rollback ends the transaction).
	if err := h.e.decorate(ctx, tx, orgID, reqs...); err != nil {
		return watchBatch{}, err
	}
	// End the transaction before the caller writes to the stream.
	if err := tx.Commit(ctx); err != nil {
		return watchBatch{}, err
	}
	slices.SortFunc(batch.rows, func(a, b watchRow) int { return cmp.Compare(a.seq, b.seq) })
	return batch, nil
}
