// SPDX-License-Identifier: FSL-1.1-ALv2

package collector

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/internal/backoff"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/notify"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sessions"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/transcripts"
)

// Collector follows the bridge exec of one session whose dev session is
// RUNNING. Exactly one collector of a session runs, on the lease holder.
type Collector struct {
	Svc *sessions.Service
	ID  string
	// Flush asks for a flush of the tail, and Poll for a new read of the dev
	// session. Neither blocks.
	Flush, Poll func()
	// LagInterval is the sampling interval of the lag metric.
	LagInterval time.Duration

	starter             sessions.Starter
	delay               backoff.Backoff
	streamGapThrottle   recoveryThrottle
	logBehindThrottle   recoveryThrottle
	credentialRefreshAt time.Time
	credentialRefreshed bool
	split               splitter
	stderr              int64
	// The tail since the last flush request.
	tailBytes, tailEvents int64
	seen, stored          atomic.Uint64
}

// outcome says why one stream ended.
type outcome uint8

const (
	// streamRotated ended with an OK status. The exec goes on.
	streamRotated outcome = iota
	// streamBroken needs a new attach after a delay.
	streamBroken
	// streamTruncated lost stdout bytes.
	streamTruncated
	// streamGap skipped a sequence.
	streamGap
	// execEnded is the end of the bridge process.
	execEnded
	// logBehind follows the diagnostic of an event log failure.
	logBehind
)

// recoveryThrottle backs off retries of one recovery cause when the replay
// does not advance the stored sequence.
type recoveryThrottle struct {
	at    uint64
	delay backoff.Backoff
}

func newRecoveryThrottle(delay backoff.Backoff) recoveryThrottle {
	return recoveryThrottle{at: ^uint64(0), delay: delay}
}

func (r *recoveryThrottle) wait(ctx context.Context, stored uint64, sleep func(context.Context, time.Duration) error) error {
	if stored != r.at {
		r.at = stored
		r.delay.Reset()
		return nil
	}
	return sleep(ctx, r.delay.Next())
}

// errStop ends the collector, because the session ended or was deleted.
var errStop = errors.New("the session ended")

// errAttachWrite marks a failed write of the attach state.
var errAttachWrite = errors.New("the attach state was not stored")

// Run collects events until the session ends or ctx is done.
func (c *Collector) Run(ctx context.Context) {
	c.starter.Svc = c.Svc
	c.delay = backoff.Backoff{Min: c.Svc.Timing.BackoffMin, Max: c.Svc.Timing.BackoffMax}
	c.streamGapThrottle = newRecoveryThrottle(c.delay)
	c.logBehindThrottle = newRecoveryThrottle(c.delay)
	stop := make(chan struct{})
	defer close(stop)
	go c.sampleLag(ctx, stop)
	err := c.collect(ctx)
	if err != nil && !errors.Is(err, errStop) && ctx.Err() == nil {
		c.Svc.Log.WarnContext(ctx, "collector_stopped", "session_id", c.ID)
	}
}

func (c *Collector) sampleLag(ctx context.Context, stop <-chan struct{}) {
	tick := time.NewTicker(c.LagInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-tick.C:
			seen, stored := c.seen.Load(), c.stored.Load()
			c.Svc.Metrics.CollectorLag(ctx, int64(max(seen, stored)-stored))
		}
	}
}

// wait sleeps before a retry and asks for the current dev session state.
func (c *Collector) wait(ctx context.Context) error {
	c.Poll()
	return backoff.Sleep(ctx, c.delay.Next())
}

// load returns the session, or errStop when nothing is left to collect.
func (c *Collector) load(ctx context.Context) (*sessions.Session, error) {
	for {
		cur, err := c.Svc.Load(ctx, c.ID)
		if errors.Is(err, sessions.ErrGone) || err == nil && cur.Ended() {
			return nil, errStop
		}
		if err == nil {
			c.stored.Store(cur.LastSequence)
			return cur, nil
		}
		if err := c.wait(ctx); err != nil {
			return nil, err
		}
	}
}

func (c *Collector) collect(ctx context.Context) error {
	for c.Svc.DB.Pool.QueryRow(ctx, "SELECT count(*),coalesce(sum(size),0)::bigint FROM transcript_tail WHERE session_id=$1", c.ID).Scan(&c.tailEvents, &c.tailBytes) != nil {
		if err := c.wait(ctx); err != nil {
			return err
		}
	}
	// The first attach of a collector recovers, because the exec can have
	// written more than SandRun retained while nobody read it.
	recovery, cause := true, metrics.Restart
	for {
		cur, err := c.load(ctx)
		if err != nil {
			return err
		}
		if cur.UnsupportedBridge() {
			_, err := c.Svc.Mutate(ctx, c.ID, func(t *sessions.Tx) error {
				return t.End(ctx, pb.SessionEndReason_SESSION_END_REASON_BRIDGE_UNSUPPORTED)
			})
			return err
		}
		if cur.BridgeExecID == nil {
			if err := c.start(ctx, cur); err != nil {
				return err
			}
			recovery = false
			continue
		}
		if recovery && cur.Runtime.BridgeStarted {
			if err := c.recover(ctx, cur, cause); err != nil {
				if err = c.retry(ctx, err); err != nil {
					return err
				}
				continue
			}
			recovery = false
			if cur, err = c.load(ctx); err != nil {
				return err
			}
		}
		stream, err := c.Svc.Executor(cur).AttachDevSessionExec(ctx, cur.OwnerUserID, &sandrunv1.AttachDevSessionExecRequest{
			OrganizationId: cur.OrganizationID, DevSessionId: cur.DevSessionID, ExecId: *cur.BridgeExecID, StdoutOffset: cur.StdoutOffset, StderrOffset: c.stderr})
		var why outcome
		if err == nil {
			c.split.reset(cur.StdoutOffset, cur.Runtime.StdoutPartial)
			why, err = c.follow(ctx, stream)
		}
		if err != nil && sandrun.Code(err) == connect.CodeNotFound && !errors.Is(err, sessions.ErrGone) {
			if err = c.unknownExec(ctx); err == nil {
				recovery = false
				continue
			}
		}
		if err != nil {
			// A commit can apply although its call failed, so BridgeStarted can
			// be set now. This attach stored nothing, and there was nothing to
			// recover before it.
			if errors.Is(err, errAttachWrite) {
				recovery = false
			}
			if err = c.retry(ctx, err); err != nil {
				return err
			}
			continue
		}
		if recovery, cause, err = c.after(ctx, why); err != nil {
			return err
		}
	}
}

// retry returns an error that ends the collector, or waits.
func (c *Collector) retry(ctx context.Context, err error) error {
	if errors.Is(err, errStop) || errors.Is(err, sessions.ErrGone) {
		return errStop
	}
	return c.wait(ctx)
}

// start starts the bridge and follows its first stream.
func (c *Collector) start(ctx context.Context, cur *sessions.Session) error {
	stream, err := c.starter.Start(ctx, cur)
	if errors.Is(err, sessions.ErrExecKnown) {
		return nil
	}
	if err != nil {
		return c.retry(ctx, err)
	}
	c.stderr = 0
	c.split.reset(0, false)
	why, err := c.follow(ctx, stream)
	if err != nil {
		return c.retry(ctx, err)
	}
	for {
		again, cause, err := c.after(ctx, why)
		if err != nil || !again {
			return err
		}
		cur, err := c.load(ctx)
		if err != nil {
			return err
		}
		if err = c.recover(ctx, cur, cause); err == nil {
			return nil
		}
		if err = c.retry(ctx, err); err != nil {
			return err
		}
	}
}

// after decides what follows the end of a stream.
func (c *Collector) after(ctx context.Context, why outcome) (recovery bool, cause metrics.Recovery, err error) {
	switch why {
	case streamTruncated:
		return true, metrics.Truncated, nil
	case streamGap, logBehind:
		// A replay that found nothing new cannot fill the gap. The log of a
		// compatible bridge always can, so wait longer each time. A repeated
		// stdout-only event-log failure diagnostic can request the same replay.
		throttle := &c.streamGapThrottle
		if why == logBehind {
			throttle = &c.logBehindThrottle
		}
		if err := throttle.wait(ctx, c.stored.Load(), backoff.Sleep); err != nil {
			return false, 0, err
		}
		if why == logBehind {
			return true, metrics.ExecEnded, nil
		}
		return true, metrics.SequenceGap, nil
	case execEnded:
		return false, 0, c.finish(ctx)
	case streamBroken:
		return false, 0, c.wait(ctx)
	}
	return false, 0, nil
}

// finish reads the events that the ended bridge logged but did not write to
// stdout, and ends the session.
func (c *Collector) finish(ctx context.Context) error {
	for {
		cur, err := c.load(ctx)
		if err != nil {
			return err
		}
		if err = c.recover(ctx, cur, metrics.ExecEnded); err == nil {
			// An end of the dev session gives the reason, not the exec.
			if cur, err = c.running(ctx); err == nil {
				if err = c.Svc.EndBridge(ctx, c.ID); err == nil {
					return errStop
				}
			}
		}
		if err = c.retry(ctx, err); err != nil {
			return err
		}
	}
}

// unknownExec handles an attach that found no exec. The exec never started,
// the processes of the guest are gone after a resume, or the bridge ended
// longer ago than SandRun keeps its result.
func (c *Collector) unknownExec(ctx context.Context) error {
	// SandRun also answers not_found when the owner left the organization.
	cur, err := c.running(ctx)
	if err != nil {
		return err
	}
	if !cur.Runtime.BridgeStarted {
		return c.start(ctx, cur)
	}
	if !cur.Runtime.CatchingUp {
		return c.finish(ctx)
	}
	if err := c.recover(ctx, cur, metrics.ExecEnded); err != nil {
		return err
	}
	if cur, err = c.load(ctx); err != nil {
		return err
	}
	c.starter = sessions.Starter{Svc: c.Svc}
	return c.start(ctx, cur)
}

// running reads the dev session again and returns the session when it still
// runs.
func (c *Collector) running(ctx context.Context) (*sessions.Session, error) {
	cur, err := c.Svc.Poll(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	if cur.Ended() {
		return nil, errStop
	}
	if cur.DevState != sandrunv1.RequestState_REQUEST_STATE_RUNNING {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("the dev session does not run"))
	}
	return cur, nil
}

// recover replays the guest event log. The cursor for the next attach is the
// stored stdout offset, which was fixed before the replay: SandRun reports no
// end of stdout, so a later end cannot be captured, and an earlier cursor only
// adds events that the sequence check drops. After a truncation the stored
// offset is not retained any more, and the attach reports the next one.
func (c *Collector) recover(ctx context.Context, cur *sessions.Session, cause metrics.Recovery) error {
	from, offset := cur.LastSequence, cur.LogEndOffset
	var replay splitter
	replay.reset(offset, false)
	var batch []*parsed
	size := 0
	apply := func() error {
		_, err := c.store(ctx, batch, metrics.Replay)
		batch, size = nil, 0
		return err
	}
	err := c.Svc.Executor(cur).ReadFile(ctx, cur.Dev(), cur.StatePath("events.jsonl"), offset, func(chunk []byte) error {
		return replay.write(chunk, func(l line) error {
			p, _, err := c.ingestLine(ctx, l, metrics.Replay, apply)
			if err != nil || p == nil {
				return err
			}
			if p.bad {
				if err := apply(); err != nil {
					return err
				}
				return c.unprocessable(ctx, p, metrics.Replay)
			}
			if p.stdoutOnly() {
				// The bridge never logs these events. They hold no position.
				return nil
			}
			batch = append(batch, p)
			if size += len(p.encoded); size >= 1<<20 || len(batch) >= batchEvents {
				return apply()
			}
			return nil
		})
	})
	if errors.Is(err, sessions.ErrGone) {
		return err
	}
	switch sandrun.Code(err) {
	case connect.CodeNotFound, connect.CodeInvalidArgument, connect.CodeOutOfRange:
		// The bridge wrote no log yet, or the agent removed it.
		err = nil
	}
	if err == nil {
		err = apply()
	}
	if err != nil {
		return err
	}
	c.Svc.Metrics.CollectorRecovery(ctx, cause)
	c.Svc.Log.InfoContext(ctx, "collector_recovered", append(cur.Attrs(), "cause", [...]string{"OUTPUT_TRUNCATED", "EXEC_ENDED", "SEQUENCE_GAP", "RESTART"}[cause],
		"from_sequence", from, "to_sequence", c.stored.Load(), "log_offset", offset, "log_end_offset", replay.start, "stdout_offset", cur.StdoutOffset)...)
	return nil
}

// follow applies the events of one stream until it ends.
func (c *Collector) follow(ctx context.Context, stream sandrun.ExecStream) (outcome, error) {
	defer stream.Close()
	attached := false
	for {
		ev, err := stream.Next()
		if errors.Is(err, io.EOF) {
			return streamRotated, nil
		}
		if err != nil {
			return streamBroken, err
		}
		// SandRun sends keepalives also before it knows whether the exec
		// exists, so a keepalive confirms nothing.
		if !attached && ev.GetKeepalive() == nil && ev.GetFailed() == nil && ev.GetSandboxEnded() == nil {
			attached = true
			if err := c.attached(ctx); err != nil {
				return 0, err
			}
			// Only now, so that the wait grows while the write fails.
			c.delay.Reset()
		}
		switch v := ev.Event.(type) {
		case *sandrunv1.DevSessionExecEvent_Stdout:
			next := c.split.next()
			if v.Stdout.Offset > next {
				return streamTruncated, c.truncated(ctx, v.Stdout.Offset)
			}
			data := v.Stdout.Data[min(next-v.Stdout.Offset, int64(len(v.Stdout.Data))):]
			why, err := c.stdout(ctx, data)
			if err != nil || why != streamRotated {
				return why, err
			}
		case *sandrunv1.DevSessionExecEvent_Stderr:
			// Never stored and never logged.
			c.stderr = max(c.stderr, v.Stderr.Offset+int64(len(v.Stderr.Data)))
		case *sandrunv1.DevSessionExecEvent_OutputTruncated:
			c.stderr = max(c.stderr, v.OutputTruncated.StderrOffset)
			if v.OutputTruncated.StdoutOffset > c.split.next() {
				return streamTruncated, c.truncated(ctx, v.OutputTruncated.StdoutOffset)
			}
		case *sandrunv1.DevSessionExecEvent_Exited, *sandrunv1.DevSessionExecEvent_Failed:
			return execEnded, nil
		case *sandrunv1.DevSessionExecEvent_SandboxEnded:
			return streamBroken, nil
		}
	}
}

// attached records that SandRun knows the exec, which also ends the catch up
// after a resume.
func (c *Collector) attached(ctx context.Context) error {
	cur, err := c.Svc.Mutate(ctx, c.ID, func(t *sessions.Tx) error {
		t.Runtime.BridgeStarted, t.Runtime.CatchingUp = true, false
		return nil
	})
	if err != nil {
		return errors.Join(err, errAttachWrite)
	}
	if cur.Ended() {
		return errStop
	}
	return nil
}

// truncated moves the stdout offset to the start of the retained output. The
// offset can be inside a line. That line is older than the replay that
// follows, because the bridge writes a line to its log first.
func (c *Collector) truncated(ctx context.Context, offset int64) error {
	_, err := c.Svc.Mutate(ctx, c.ID, func(t *sessions.Tx) error {
		t.StdoutOffset, t.Runtime.StdoutPartial = offset, true
		return nil
	})
	return err
}

const batchEvents = 200

const largeLineBytes = 1 << 20

// One permit covers decoding and storing large lines across all collectors.
var largeLinePermit = make(chan struct{}, 1)

// ingestLine returns a parsed line for the caller to handle, or nil when a
// large logged event was stored on its own. The flush closes the previous
// batch before this collector waits for the permit.
func (c *Collector) ingestLine(ctx context.Context, l line, source metrics.Source, flush func() error) (*parsed, bool, error) {
	if len(l.data) <= largeLineBytes {
		return parse(l), false, nil
	}
	if err := flush(); err != nil {
		return nil, false, err
	}
	select {
	case <-ctx.Done():
		return nil, false, ctx.Err()
	case largeLinePermit <- struct{}{}:
	}
	defer func() { <-largeLinePermit }()
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	p := parse(l)
	if p.bad || p.stdoutOnly() {
		// Only diagnostic metadata remains, so unrelated work can run
		// after the permit is released.
		return p, false, nil
	}
	gap, err := c.store(ctx, []*parsed{p}, source)
	return nil, gap, err
}

// stdout applies one output chunk. Lines share a transaction until one of
// them needs work outside of it.
func (c *Collector) stdout(ctx context.Context, data []byte) (outcome, error) {
	var batch []*parsed
	why := streamRotated
	errEnd := errors.New("stream end")
	endOnGap := func(gap bool, err error) error {
		if err == nil && gap {
			why, err = streamGap, errEnd
		}
		return err
	}
	apply := func() error {
		if len(batch) == 0 {
			return nil
		}
		gap, err := c.store(ctx, batch, metrics.Stream)
		batch = nil
		return endOnGap(gap, err)
	}
	err := c.split.write(data, func(l line) error {
		p, gap, err := c.ingestLine(ctx, l, metrics.Stream, apply)
		if p == nil || err != nil {
			return endOnGap(gap, err)
		}
		if !p.bad && !p.stdoutOnly() {
			batch = append(batch, p)
			if len(batch) >= batchEvents {
				return apply()
			}
			return nil
		}
		if err := apply(); err != nil {
			return err
		}
		if p.bad {
			return c.unprocessable(ctx, p, metrics.Stream)
		}
		behind, err := c.diagnostic(ctx, p)
		if err == nil && behind {
			why, err = logBehind, errEnd
		}
		return err
	})
	if err == nil {
		err = apply()
	}
	if errors.Is(err, errEnd) {
		err = nil
	}
	return why, err
}

// store applies logged events in one transaction. It reports a skipped
// sequence. The stored stdout offset then is the start of that line.
func (c *Collector) store(ctx context.Context, batch []*parsed, source metrics.Source) (gap bool, err error) {
	if len(batch) == 0 {
		return false, nil
	}
	for _, p := range batch {
		if p.event.Sequence > c.seen.Load() {
			c.seen.Store(p.event.Sequence)
		}
	}
	var flush, unsupported bool
	var bytes, events int64
	cur, err := c.Svc.Mutate(ctx, c.ID, func(t *sessions.Tx) error {
		var sequences []int64
		var encoded [][]byte
		var ages []time.Duration
		asked := ""
		for _, p := range batch {
			if t.EndReason != nil {
				break
			}
			switch ev := p.event; {
			case ev.Sequence > t.LastSequence+1:
				gap = true
			case ev.Sequence == t.LastSequence+1:
				if v := ev.GetHello().GetProtocolVersion(); ev.GetHello() != nil && !sessions.SupportedBridge(v.GetMajor(), v.GetMinor()) {
					unsupported = true
					break
				}
				sequences, encoded = append(sequences, int64(ev.Sequence)), append(encoded, p.encoded)
				ages = append(ages, age(t.Now, ev))
				bytes += int64(len(p.encoded))
				t.LastSequence, t.LogEndOffset = ev.Sequence, int64(ev.LogEndOffset)
				if id := ev.GetPermissionRequest().GetPermissionRequestId(); id != "" && t.PermissionMode == pb.PermissionMode_PERMISSION_MODE_ASK {
					asked = id
				}
				ended, err := c.apply(ctx, t, ev)
				if err != nil {
					return err
				}
				flush = flush || ended
			}
			if unsupported {
				if err := t.End(ctx, pb.SessionEndReason_SESSION_END_REASON_BRIDGE_UNSUPPORTED); err != nil {
					return err
				}
				break
			}
			if gap {
				break
			}
			if source == metrics.Stream {
				t.StdoutOffset, t.Runtime.StdoutPartial = p.end, false
			}
		}
		// A replay can hold the answer of an older request too.
		if _, pending := t.Runtime.Permissions[asked]; pending {
			t.Notify(notify.PermissionRequested)
		}
		events = int64(len(sequences))
		if events == 0 {
			return nil
		}
		t.OnCommit(func() {
			for _, d := range ages {
				c.Svc.Metrics.EventAge(ctx, d)
			}
		})
		_, err := t.Exec(ctx, `INSERT INTO transcript_tail(session_id,sequence,event,size)
 SELECT $1,s,e,octet_length(e) FROM unnest($2::bigint[],$3::bytea[]) AS u(s,e)`, t.ID, sequences, encoded)
		return err
	})
	if err != nil {
		return false, err
	}
	c.stored.Store(cur.LastSequence)
	c.tailBytes += bytes
	c.tailEvents += events
	if flush || c.tailBytes >= transcripts.FlushBytes || c.tailEvents >= transcripts.FlushEvents {
		c.tailBytes, c.tailEvents = 0, 0
		c.Flush()
	}
	if cur.Ended() {
		return false, errStop
	}
	return gap, nil
}

// unprocessable ends the session for a line of an incompatible producer. The
// record holds metadata only, never the line or a decoder error.
func (c *Collector) unprocessable(ctx context.Context, p *parsed, source metrics.Source) error {
	ended := false
	cur, err := c.Svc.Mutate(ctx, c.ID, func(t *sessions.Tx) error {
		if ended = t.EndReason == nil; ended {
			return t.End(ctx, pb.SessionEndReason_SESSION_END_REASON_BRIDGE_UNSUPPORTED)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if ended {
		c.Svc.Metrics.UnprocessableLine(ctx, p.reason, source)
		c.Svc.Log.WarnContext(ctx, "bridge_line_unprocessable", append(cur.Attrs(), "reason", [...]string{"LINE_TOO_LONG", "UNPARSABLE"}[p.reason],
			"source", [...]string{"STREAM", "REPLAY"}[source], "expected_sequence", cur.LastSequence+1, "line_offset", p.start, "line_size", p.end-p.start)...)
	}
	return errStop
}

// diagnostic handles a stdout-only event. It changes only the stdout offset.
// Behind reports that the guest log holds an event that is not stored yet.
func (c *Collector) diagnostic(ctx context.Context, p *parsed) (behind bool, err error) {
	if p.event.GetCredentialUpdate() != nil {
		cur, err := c.load(ctx)
		if err != nil {
			return false, err
		}
		// Read the file before the next line, because an exit that follows ends
		// the session and its sandbox.
		if p.event.GetCredentialUpdate().Kind == pb.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON {
			if c.credentialRefreshed {
				if wait := c.Svc.Timing.BackoffMin - time.Since(c.credentialRefreshAt); wait > 0 {
					if err := backoff.Sleep(ctx, wait); err != nil {
						return false, err
					}
				}
			}
			c.Svc.RefreshCredential(ctx, cur)
			c.credentialRefreshAt = time.Now()
			c.credentialRefreshed = true
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
		}
	}
	first := false
	cur, err := c.Svc.Mutate(ctx, c.ID, func(t *sessions.Tx) error {
		if first = t.StdoutOffset < p.end; first {
			t.StdoutOffset, t.Runtime.StdoutPartial = p.end, false
		}
		return nil
	})
	if err != nil || p.event.GetBridgeError() == nil {
		return false, err
	}
	if first {
		c.Svc.Metrics.BridgeError(ctx, p.event.GetBridgeError().Kind)
		c.Svc.Log.WarnContext(ctx, "bridge_event_log_failed", append(cur.Attrs(), "kind", "EVENT_LOG_WRITE_FAILED",
			"sequence", p.event.Sequence, "log_end_offset", p.event.LogEndOffset)...)
	}
	return cur.LastSequence < p.event.Sequence || uint64(cur.LogEndOffset) < p.event.LogEndOffset, nil
}
