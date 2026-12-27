// SPDX-License-Identifier: FSL-1.1-ALv2

// Package jobs runs the background components of the lease holder.
package jobs

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/events"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/membership"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/secrets"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sessions"
)

// Intervals holds the job intervals of the contract. Tests shorten them.
type Intervals struct {
	// Startup is the delay of the first recovery and reconciliation run.
	Startup time.Duration
	Recover time.Duration
	// Reconcile is the interval of the membership reconciliation.
	Reconcile time.Duration
	Retention time.Duration
	Sweep     time.Duration
	Reencrypt time.Duration
	Cleanup   time.Duration
	Sample    time.Duration
	Lag       time.Duration
	// Scan finds sessions whose notification was lost.
	Scan time.Duration
}

// DefaultIntervals returns the values of the contract.
func DefaultIntervals() Intervals {
	return Intervals{Startup: time.Minute, Recover: time.Minute, Reconcile: 15 * time.Minute, Retention: time.Minute, Sweep: 30 * time.Second,
		Reencrypt: 24 * time.Hour, Cleanup: 5 * time.Minute, Sample: 30 * time.Second, Lag: 30 * time.Second, Scan: time.Minute}
}

// Runner owns the background work while its instance holds the lease.
type Runner struct {
	DB         *db.DB
	Sessions   *sessions.Service
	Hub        *events.Hub
	Reconciler *membership.Reconciler
	Keys       *secrets.Keyring
	Metrics    *metrics.Metrics
	Log        *slog.Logger
	Intervals  Intervals

	mu      sync.Mutex
	workers map[string]*worker
}

// Run works until ctx ends and every component stopped.
func (r *Runner) Run(ctx context.Context) {
	i := r.Intervals
	var group sync.WaitGroup
	every := func(name string, first, interval time.Duration, job func(context.Context) error) {
		group.Go(func() {
			for wait := first; ; wait = interval {
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				if err := job(ctx); err != nil && ctx.Err() == nil {
					// Errors can quote values, so the record names only the job.
					r.Log.WarnContext(ctx, "job_failed", "job", name)
				}
			}
		})
	}
	every("session_creation_recovery", i.Startup, i.Recover, r.Sessions.RecoverIntents)
	every("membership_reconciliation", i.Startup, i.Reconcile, r.Reconciler.Run)
	if directory := r.Reconciler.Directory; directory != nil {
		every("directory_activation", 0, i.Recover, directory.Activate)
	}
	every("paused_retention", 0, i.Retention, r.Sessions.ExpirePaused)
	every("object_deletion", 0, i.Sweep, r.Sessions.Uploader.Sweep)
	every("reencryption", i.Startup, i.Reencrypt, func(ctx context.Context) error { _, err := r.Keys.ReencryptOldKeys(ctx, r.DB); return err })
	every("cleanup", i.Startup, i.Cleanup, r.cleanup)
	every("metrics", 0, i.Sample, r.sample)
	group.Go(func() { r.supervise(ctx) })
	group.Wait()
	// The next lease holder reports the sessions from now on.
	r.record(context.WithoutCancel(ctx), nil)
}

func (r *Runner) cleanup(ctx context.Context) error {
	if _, err := r.DB.Pool.Exec(ctx, "DELETE FROM input_idempotency WHERE created_at<now()-interval '24 hours'"); err != nil {
		return err
	}
	_, err := r.DB.Pool.Exec(ctx, "DELETE FROM session_viewers WHERE heartbeat_at<now()-interval '90 seconds'")
	return err
}

type group struct {
	State  pb.SessionState
	Vendor pb.AgentVendor
}

func (r *Runner) sample(ctx context.Context) error {
	rows, err := r.DB.Pool.Query(ctx, "SELECT state,vendor,count(*) FROM sessions GROUP BY 1,2")
	if err != nil {
		return err
	}
	counts := map[group]int64{}
	var g group
	var n int64
	_, err = pgx.ForEachRow(rows, []any{&g.State, &g.Vendor, &n}, func() error { counts[g] = n; return nil })
	if err == nil {
		r.record(ctx, counts)
	}
	return err
}

// record writes every combination, because a gauge keeps its last value.
func (r *Runner) record(ctx context.Context, counts map[group]int64) {
	for state := range pb.SessionState_name {
		for vendor := range pb.AgentVendor_name {
			if state != 0 && vendor != 0 {
				g := group{pb.SessionState(state), pb.AgentVendor(vendor)}
				r.Metrics.Sessions(ctx, g.State, g.Vendor, counts[g])
			}
		}
	}
}

// supervise runs one worker for each session that needs background work: a
// session that did not end, or an ended one whose dev session or tail is left.
func (r *Runner) supervise(ctx context.Context) {
	r.mu.Lock()
	r.workers = map[string]*worker{}
	r.mu.Unlock()
	sub := r.Hub.Subscribe(func(c events.Change) bool { return c.Metadata })
	defer sub.Close()
	var group sync.WaitGroup
	defer group.Wait()
	scan := time.NewTicker(r.Intervals.Scan)
	defer scan.Stop()
	r.scan(ctx, &group)
	for {
		select {
		case <-ctx.Done():
			return
		case <-scan.C:
			r.scan(ctx, &group)
		case <-sub.C():
			changes, lost := sub.Take()
			if lost {
				r.scan(ctx, &group)
				r.wakeAll()
			}
			for id, c := range changes {
				if !c.Deleted {
					r.ensure(ctx, &group, id, false, 0)
				} else {
					r.wake(id)
				}
			}
		}
	}
}

func (r *Runner) wake(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w := r.workers[id]; w != nil {
		signal(w.wake)
	}
}
func (r *Runner) wakeAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, w := range r.workers {
		signal(w.wake)
	}
}

func (r *Runner) scan(ctx context.Context, group *sync.WaitGroup) {
	rows, err := r.DB.Pool.Query(ctx, `SELECT s.session_id::text,EXISTS(SELECT 1 FROM transcript_uploads u WHERE u.session_id=s.session_id),s.dev_state=9
 FROM sessions s WHERE s.state<>10 OR s.dev_cleanup OR EXISTS(SELECT 1 FROM transcript_tail t WHERE t.session_id=s.session_id)
 OR EXISTS(SELECT 1 FROM transcript_uploads u WHERE u.session_id=s.session_id)`)
	if err == nil {
		var id string
		var interrupted, paused bool
		_, err = pgx.ForEachRow(rows, []any{&id, &interrupted, &paused}, func() error {
			spread := time.Duration(0)
			if paused {
				// Paused sessions change rarely. Do not read all of them at once
				// after a restart.
				spread = rand.N(r.Sessions.Timing.Poll)
			}
			r.ensure(ctx, group, id, interrupted, spread)
			return nil
		})
	}
	if err != nil && ctx.Err() == nil {
		r.Log.WarnContext(ctx, "session_scan_failed")
	}
}

// ensure starts the worker of a session or wakes it.
func (r *Runner) ensure(ctx context.Context, group *sync.WaitGroup, id string, interrupted bool, delay time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w := r.workers[id]; w != nil {
		if !interrupted && delay == 0 {
			signal(w.wake)
		}
		return
	}
	w := &worker{r: r, id: id, wake: make(chan struct{}, 1), poll: make(chan struct{}, 1), flush: make(chan struct{}, 1)}
	if delay > 0 {
		w.lastPoll = time.Now().Add(delay - r.Sessions.Timing.PausedPoll)
	}
	if interrupted {
		signal(w.flush)
	}
	r.workers[id] = w
	group.Go(func() {
		w.run(ctx)
		r.mu.Lock()
		delete(r.workers, id)
		r.mu.Unlock()
	})
}
