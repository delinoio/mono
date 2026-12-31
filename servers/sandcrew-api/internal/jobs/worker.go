// SPDX-License-Identifier: FSL-1.1-ALv2

package jobs

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/delinoio/mono/internal/backoff"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/collector"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/membership"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sessions"
)

// retry is the backoff of one kind of work of a session.
type retry struct {
	backoff.Backoff
	at time.Time
}

func (r *retry) due(now time.Time) bool { return !now.Before(r.at) }
func (r *retry) done(err error) {
	if err == nil {
		r.Reset()
		r.at = time.Time{}
		return
	}
	r.at = time.Now().Add(r.Next())
}

// worker does the background work of one session on the lease holder. All of
// its work runs in one loop, except the collector and the flusher.
type worker struct {
	r    *Runner
	id   string
	wake chan struct{}

	poll  chan struct{}
	flush chan struct{}

	polling, pausing, resuming, delivering, ending retry
	lastPoll                                       time.Time
	flushing                                       sync.Mutex
	stopCollector                                  context.CancelFunc
	collecting                                     chan struct{}
	// collected is the DevRevision of the session when the collector started.
	collected int64
}

func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

func (w *worker) run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	t := w.r.Sessions.Timing
	for _, b := range []*retry{&w.polling, &w.pausing, &w.resuming, &w.delivering, &w.ending} {
		b.Min, b.Max = t.BackoffMin, t.BackoffMax
	}
	var flusher sync.WaitGroup
	flusher.Go(func() { w.flushes(ctx) })
	defer flusher.Wait()
	defer cancel()
	defer w.collect(ctx, nil)
	for ctx.Err() == nil {
		cur, err := w.r.Sessions.Load(ctx, w.id)
		if errors.Is(err, sessions.ErrGone) {
			return
		}
		next := t.BackoffMin
		if err == nil {
			if cur.Ended() {
				w.collect(ctx, nil)
				if w.finish(ctx, cur) {
					return
				}
				next = time.Until(w.ending.at)
			} else {
				next = w.step(sandrun.WithOrigin(ctx, cur.Runtime.OriginClientID), cur)
			}
		}
		timer := time.NewTimer(max(next, time.Millisecond))
		select {
		case <-ctx.Done():
		case <-w.wake:
		case <-w.poll:
			// A disturbed stream often follows a change of the dev session.
			if w.polling.due(time.Now()) {
				w.lastPoll = time.Time{}
			}
		case <-w.collecting:
			w.collect(ctx, nil)
		case <-timer.C:
		}
		timer.Stop()
	}
}

// step does the due work and returns how long nothing else is due.
func (w *worker) step(ctx context.Context, cur *sessions.Session) time.Duration {
	s, t := w.r.Sessions, w.r.Sessions.Timing
	if cur.Runtime.MembershipID == "" {
		w.collect(ctx, nil)
		return membership.TTL
	}
	if _, err := s.Directory.Require(ctx, cur.OwnerUserID, cur.OrganizationID, cur.Runtime.OriginClientID, cur.Runtime.MembershipID, membership.Member); err != nil {
		w.collect(ctx, nil)
		return membership.TTL
	}
	next := min(t.Evaluate, membership.TTL)
	after := func(at time.Time) { next = min(next, time.Until(at)) }
	interval := t.Poll
	if cur.DevState == sandrunv1.RequestState_REQUEST_STATE_PAUSED {
		interval = t.PausedPoll
	}
	if cur.Runtime.Stale {
		interval = 0
	}
	if at := maxTime(w.lastPoll.Add(interval), w.polling.at); !time.Now().Before(at) {
		w.lastPoll = time.Now()
		_, err := s.Poll(ctx, w.id)
		if w.polling.done(err); err != nil {
			w.lastPoll = time.Time{}
		}
		return 0
	} else {
		after(at)
	}

	w.collect(ctx, cur)
	switch {
	case cur.Runtime.PauseRequested && cur.DevState == sandrunv1.RequestState_REQUEST_STATE_RUNNING:
		if w.pausing.due(time.Now()) {
			// Flush before both manual and delayed pauses. The tail retains
			// events that R2 did not take for the next flush.
			if w.flushOnce(ctx) != nil {
				signal(w.flush)
			}
			w.pausing.done(s.Pause(ctx, cur))
			return max(time.Until(w.pausing.at), 0)
		}
		after(w.pausing.at)
	case cur.DevState == sandrunv1.RequestState_REQUEST_STATE_PAUSED && cur.Runtime.ResumeAfterPause:
		if w.resuming.due(time.Now()) {
			_, err := s.Resume(ctx, cur)
			w.resuming.done(err)
			return max(time.Until(w.resuming.at), 0)
		}
		after(w.resuming.at)
	case cur.SandboxOwned && cur.State == pb.SessionState_SESSION_STATE_WAITING_FOR_INPUT:
		wait, err := s.PauseDue(ctx, cur)
		if err == nil && wait <= 0 {
			var pausing bool
			if pausing, err = s.BeginPause(ctx, w.id); err == nil && pausing {
				return 0
			}
			wait = t.BackoffMin
		}
		if err != nil {
			wait = t.BackoffMin
		}
		next = min(next, wait)
	}
	if cur.Deliverable() {
		if waiting, err := s.HasUndelivered(ctx, w.id); err != nil || waiting {
			if w.delivering.due(time.Now()) {
				w.delivering.done(s.Deliver(ctx, w.id))
			}
			if !w.delivering.at.IsZero() {
				after(w.delivering.at)
			}
		}
	}
	return next
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// collect keeps one collector while the dev session runs. A collector goes on
// while the sandbox is PAUSING, because events can still arrive.
//
// Only a new attach ends the catch up after a resume. A collector that started
// before the server read the resume can be attached already, with a stream that
// stays open, so another collector replaces it.
func (w *worker) collect(ctx context.Context, cur *sessions.Session) {
	if cur != nil {
		switch cur.DevState {
		case sandrunv1.RequestState_REQUEST_STATE_RUNNING:
			if w.collecting != nil {
				if !cur.Runtime.CatchingUp || cur.Runtime.DevRevision == w.collected {
					return
				}
				w.r.Log.InfoContext(ctx, "collector_replaced", append(cur.Attrs(), "reason", "RESUMED")...)
				w.stop()
			}
			c := &collector.Collector{Svc: w.r.Sessions, ID: w.id, LagInterval: w.r.Intervals.Lag,
				Flush: func() { signal(w.flush) }, Poll: func() { signal(w.poll) }}
			run, stop := context.WithCancel(ctx)
			done := make(chan struct{})
			w.stopCollector, w.collecting, w.collected = stop, done, cur.Runtime.DevRevision
			go func() { defer close(done); c.Run(run) }()
			return
		case sandrunv1.RequestState_REQUEST_STATE_PAUSING:
			return
		}
	}
	w.stop()
}

// stop ends the collector and waits for it.
func (w *worker) stop() {
	if w.collecting != nil {
		w.stopCollector()
		<-w.collecting
		w.stopCollector, w.collecting = nil, nil
	}
}

// finish deletes the dev session of an ended session and flushes its tail. It
// reports whether nothing is left to do.
func (w *worker) finish(ctx context.Context, cur *sessions.Session) bool {
	if !w.ending.due(time.Now()) {
		return false
	}
	var err error
	if cur.DevCleanup {
		err = w.r.Sessions.DeleteDev(ctx, cur)
	}
	err = errors.Join(err, w.flushOnce(ctx))
	w.ending.done(err)
	return err == nil
}

// flushes moves the tail to R2 when the collector asks for it, and repeats a
// failed attempt.
func (w *worker) flushes(ctx context.Context) {
	b := backoff.Backoff{Min: w.r.Sessions.Timing.BackoffMin, Max: w.r.Sessions.Timing.BackoffMax}
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.flush:
		}
		for w.flushOnce(ctx) != nil {
			if backoff.Sleep(ctx, b.Next()) != nil {
				return
			}
		}
		b.Reset()
	}
}

// flushOnce makes one attempt for the whole tail.
func (w *worker) flushOnce(ctx context.Context) error {
	w.flushing.Lock()
	defer w.flushing.Unlock()
	for {
		more, err := w.r.Sessions.Uploader.Flush(ctx, w.id)
		if err != nil {
			if ctx.Err() == nil {
				w.r.Log.WarnContext(ctx, "transcript_flush_failed", "session_id", w.id)
			}
			return err
		}
		if !more {
			return nil
		}
	}
}
