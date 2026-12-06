// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

const (
	requestGaugeQuery = "SELECT kind, priority, state, count(*) FROM requests WHERE state = ANY($1) GROUP BY kind, priority, state"
	runnerGaugeQuery  = "SELECT kind, guest_os, state, count(*) FROM runners WHERE state = ANY($1) GROUP BY kind, guest_os, state"
)

type gaugeCounts map[[3]string]int64

type workGaugeSnapshot struct {
	requests gaugeCounts
	runners  gaugeCounts
}

type gaugeQuery func(context.Context, string, ...any) (pgx.Rows, error)

// RunGauges samples sandrun_requests and sandrun_runners while the lease is held.
func (e *Engine) RunGauges(ctx context.Context) error {
	var published atomic.Pointer[workGaugeSnapshot]
	stopObserving := e.m.ObserveWorkGauges(ctx, func() (requests, runners map[[3]string]int64) {
		snapshot := published.Load()
		if snapshot == nil {
			return nil, nil
		}
		return snapshot.requests, snapshot.runners
	})
	defer stopObserving()

	return runGaugeCollectors(ctx, e.svc.DB.Pool.Query, e.svc.Logger, e.timing.GaugeInterval, &published)
}

// runGaugeCollectors samples each aggregate in its own goroutine so that a
// pending query for one aggregate never delays the other. Each query ends at
// its own deadline of one interval or at lease loss, whichever comes first. It
// returns after both goroutines have ended.
func runGaugeCollectors(ctx context.Context, query gaugeQuery, logger *slog.Logger, interval time.Duration, published *atomic.Pointer[workGaugeSnapshot]) error {
	var mu sync.Mutex
	// publish replaces one aggregate in the snapshot and keeps the other as is.
	publish := func(update func(*workGaugeSnapshot)) {
		mu.Lock()
		defer mu.Unlock()
		var next workGaugeSnapshot
		if current := published.Load(); current != nil {
			next = *current
		}
		update(&next)
		published.Store(&next)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		collectGauge(ctx, query, logger, interval, "sandrun_requests", requestGaugeQuery, openRequestStates,
			func(kind, priority, state int16) [3]string {
				return [3]string{kindLabel(sandrunv1.WorkloadKind(kind)), priorityLabel(sandrunv1.Priority(priority)), reqStateLabel(sandrunv1.RequestState(state))}
			},
			func(counts gaugeCounts) { publish(func(s *workGaugeSnapshot) { s.requests = counts }) },
			func() gaugeCounts { return published.Load().requestCounts() })
	}()
	go func() {
		defer wg.Done()
		collectGauge(ctx, query, logger, interval, "sandrun_runners", runnerGaugeQuery, openRunnerStates,
			func(kind, guest, state int16) [3]string {
				return [3]string{kindLabel(sandrunv1.WorkloadKind(kind)), guestLabel(sandrunv1.GuestOs(guest)), runStateLabel(sandrunv1.RunnerState(state))}
			},
			func(counts gaugeCounts) { publish(func(s *workGaugeSnapshot) { s.runners = counts }) },
			func() gaugeCounts { return published.Load().runnerCounts() })
	}()
	wg.Wait()
	return ctx.Err()
}

func (s *workGaugeSnapshot) requestCounts() gaugeCounts {
	if s == nil {
		return nil
	}
	return s.requests
}

func (s *workGaugeSnapshot) runnerCounts() gaugeCounts {
	if s == nil {
		return nil
	}
	return s.runners
}

// collectGauge samples one aggregate at acquisition and every interval. A
// failed query, a timed out query and a query that finishes after its own
// deadline keep the last complete counts.
func collectGauge(ctx context.Context, query gaugeQuery, logger *slog.Logger, interval time.Duration, gauge, statement string, states []int16, labels func(int16, int16, int16) [3]string, publish func(gaugeCounts), previous func() gaugeCounts) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for ctx.Err() == nil {
		queryCtx, cancel := context.WithTimeout(ctx, interval)
		counts, err := sampleGauge(queryCtx, query, statement, states, previous(), labels)
		if err == nil {
			// A sample that completes after its deadline is stale: discard it
			// even when the driver returned complete rows without an error.
			if lateErr := queryCtx.Err(); lateErr != nil {
				err = lateErr
			} else if deadline, ok := queryCtx.Deadline(); ok && !time.Now().Before(deadline) {
				err = context.DeadlineExceeded
			}
		}
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			logger.WarnContext(ctx, "work_gauge_sample_failed", slog.String("gauge", gauge), slog.Any("error", err))
		} else {
			publish(counts)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func sampleGauge(ctx context.Context, query gaugeQuery, statement string, states []int16, previous gaugeCounts, labels func(int16, int16, int16) [3]string) (gaugeCounts, error) {
	rows, err := query(ctx, statement, states)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(gaugeCounts, len(previous))
	for rows.Next() {
		var kind, dimension, state int16
		var count int64
		if err := rows.Scan(&kind, &dimension, &state, &count); err != nil {
			return nil, err
		}
		counts[labels(kind, dimension, state)] = count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for group := range previous {
		if _, ok := counts[group]; !ok {
			counts[group] = 0
		}
	}
	return counts, nil
}
