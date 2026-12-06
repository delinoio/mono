// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

type gaugeRow struct {
	kind, dimension, state int16
	count                  int64
}

type gaugeRows struct {
	pgx.Rows
	data         []gaugeRow
	cursor       int
	scanErr      error
	iterationErr error
	closed       bool
}

func (r *gaugeRows) Next() bool {
	if r.cursor == len(r.data) {
		r.Close()
		return false
	}
	r.cursor++
	return true
}

func (r *gaugeRows) Close()     { r.closed = true }
func (r *gaugeRows) Err() error { return r.iterationErr }

func (r *gaugeRows) Scan(dest ...any) error {
	if r.cursor == 2 && r.scanErr != nil {
		return r.scanErr
	}
	row := r.data[r.cursor-1]
	*dest[0].(*int16), *dest[1].(*int16), *dest[2].(*int16), *dest[3].(*int64) = row.kind, row.dimension, row.state, row.count
	return nil
}

func TestSampleGauge(t *testing.T) {
	kind := int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION)
	normal := int16(sandrunv1.Priority_PRIORITY_NORMAL)
	high := int16(sandrunv1.Priority_PRIORITY_HIGH)
	request := [3]string{"DEV_SESSION", "NORMAL", "QUEUED"}
	oldRequest := [3]string{"DEV_SESSION", "HIGH", "STARTING"}
	// Expectations are built by functions so that no expected map is shared with
	// a sample or with a published earlier generation.
	wantPrevious := func() gaugeCounts { return gaugeCounts{request: 2, oldRequest: 3} }
	wantComplete := func() gaugeCounts { return gaugeCounts{request: 7, oldRequest: 0} }
	wantEmpty := func() gaugeCounts { return gaugeCounts{request: 0, oldRequest: 0} }
	previous := wantPrevious()
	labels := func(kind, priority, state int16) [3]string {
		return [3]string{kindLabel(sandrunv1.WorkloadKind(kind)), priorityLabel(sandrunv1.Priority(priority)), reqStateLabel(sandrunv1.RequestState(state))}
	}
	rows := []gaugeRow{{kind, normal, int16(reqQueued), 7}, {kind, high, int16(reqQueued), 9}}
	failure := errors.New("grouped query fixture error")

	for _, phase := range []string{"query", "scan", "iteration"} {
		t.Run(phase, func(t *testing.T) {
			var opened *gaugeRows
			query := func(context.Context, string, ...any) (pgx.Rows, error) {
				fixture := &gaugeRows{data: rows[:1]}
				switch phase {
				case "query":
					return nil, failure
				case "scan":
					fixture.data = rows
					fixture.scanErr = failure
				case "iteration":
					fixture.data = rows[1:]
					fixture.iterationErr = failure
				}
				opened = fixture
				return fixture, nil
			}
			counts, err := sampleGauge(t.Context(), query, requestGaugeQuery, openRequestStates, previous, labels)
			if !errors.Is(err, failure) || counts != nil {
				t.Fatalf("sampleGauge() = %v, %v, want nil counts and the fixture error", counts, err)
			}
			if opened != nil && !opened.closed {
				t.Fatal("sample left rows open")
			}
			if !maps.Equal(previous, wantPrevious()) {
				t.Fatalf("failed sample changed the previous generation: %v", previous)
			}
		})
	}

	complete, err := sampleGauge(t.Context(), func(context.Context, string, ...any) (pgx.Rows, error) {
		return &gaugeRows{data: rows[:1]}, nil
	}, requestGaugeQuery, openRequestStates, previous, labels)
	if err != nil || !maps.Equal(complete, wantComplete()) {
		t.Fatalf("complete sample = %v, %v", complete, err)
	}
	if !maps.Equal(previous, wantPrevious()) {
		t.Fatalf("complete sample changed the previous generation: %v", previous)
	}
	empty, err := sampleGauge(t.Context(), func(context.Context, string, ...any) (pgx.Rows, error) {
		return &gaugeRows{}, nil
	}, requestGaugeQuery, openRequestStates, complete, labels)
	if err != nil || !maps.Equal(empty, wantEmpty()) {
		t.Fatalf("empty sample = %v, %v", empty, err)
	}
	// Earlier generations stay published and must not change.
	if !maps.Equal(previous, wantPrevious()) || !maps.Equal(complete, wantComplete()) {
		t.Fatalf("empty sample changed an earlier generation: previous = %v, complete = %v", previous, complete)
	}
}

// TestRunGaugeCollectorsIndependentQueries holds one aggregate until its
// context ends and expects the other aggregate to keep publishing fresh counts.
func TestRunGaugeCollectorsIndependentQueries(t *testing.T) {
	kind := int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION)
	normal := int16(sandrunv1.Priority_PRIORITY_NORMAL)
	linux := int16(sandrunv1.GuestOs_GUEST_OS_LINUX)
	request := [3]string{"DEV_SESSION", "NORMAL", "QUEUED"}
	runner := [3]string{"DEV_SESSION", "LINUX", "WARM"}
	const interval = 20 * time.Millisecond

	for _, held := range []string{requestGaugeQuery, runnerGaugeQuery} {
		t.Run(map[string]string{requestGaugeQuery: "requests held", runnerGaugeQuery: "runners held"}[held], func(t *testing.T) {
			var calls, heldCalls, heldEnded atomic.Int64
			var fresh atomic.Int64 // sequence number returned to the free aggregate
			query := func(ctx context.Context, sql string, _ ...any) (pgx.Rows, error) {
				calls.Add(1)
				if sql == held {
					if heldCalls.Add(1) == 1 {
						// The first query for the held aggregate completes, so a
						// last complete sample exists.
						return gaugeFixtureRows(sql, kind, normal, linux, 1), nil
					}
					<-ctx.Done()
					heldEnded.Add(1)
					return nil, ctx.Err()
				}
				return gaugeFixtureRows(sql, kind, normal, linux, fresh.Add(1)+1), nil
			}

			var published atomic.Pointer[workGaugeSnapshot]
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() {
				done <- runGaugeCollectors(ctx, query, slog.New(slog.NewTextHandler(io.Discard, nil)), interval, &published)
			}()

			freeCount := func(s *workGaugeSnapshot) int64 {
				if held == requestGaugeQuery {
					return s.runners[runner]
				}
				return s.requests[request]
			}
			heldCount := func(s *workGaugeSnapshot) int64 {
				if held == requestGaugeQuery {
					return s.requests[request]
				}
				return s.runners[runner]
			}
			var seen int64
			deadline := time.Now().Add(10 * time.Second)
			updates := 0
			// The free aggregate publishes at acquisition and on every tick, so a
			// third update can land at the same instant as the held query's own
			// deadline. Wait for both instead of racing the deadline timer.
			for updates < 3 || heldEnded.Load() == 0 {
				if time.Now().After(deadline) {
					t.Fatalf("free gauge updates = %d, held queries ended = %d; want 3 updates and an ended held query", updates, heldEnded.Load())
				}
				if s := published.Load(); s != nil && freeCount(s) > seen {
					seen = freeCount(s)
					updates++
				}
				time.Sleep(time.Millisecond)
			}
			// The pending query ended at its own deadline, not at lease loss,
			// and the delayed gauge kept its last complete counts.
			if heldEnded.Load() == 0 {
				t.Fatal("pending query did not end at its own deadline before lease loss")
			}
			if got := heldCount(published.Load()); got != 1 {
				t.Fatalf("delayed gauge = %d, want last complete count 1", got)
			}

			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("runGaugeCollectors() = %v, want context.Canceled", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("collectors did not retire on lease loss")
			}
			// All collector goroutines have ended: no query may start afterwards.
			before := calls.Load()
			time.Sleep(5 * interval)
			if calls.Load() != before {
				t.Fatal("a query started after lease loss")
			}
		})
	}
}

// TestRunGaugeCollectorsLeaseLossEndsPendingQuery checks that lease loss ends
// pending queries before their own deadline.
func TestRunGaugeCollectorsLeaseLossEndsPendingQuery(t *testing.T) {
	for _, held := range []string{requestGaugeQuery, runnerGaugeQuery} {
		t.Run(held[:20], func(t *testing.T) {
			started := make(chan struct{}, 1)
			query := func(ctx context.Context, sql string, _ ...any) (pgx.Rows, error) {
				if sql != held {
					return &gaugeRows{}, nil
				}
				select {
				case started <- struct{}{}:
				default:
				}
				<-ctx.Done()
				return nil, ctx.Err()
			}
			var published atomic.Pointer[workGaugeSnapshot]
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() {
				done <- runGaugeCollectors(ctx, query, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour, &published)
			}()
			<-started
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("runGaugeCollectors() = %v, want context.Canceled", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("pending query outlived lease loss")
			}
		})
	}
}

// TestRunGaugeCollectorsDiscardsLateSample checks that a query that returns
// complete rows without an error after its own deadline does not replace the
// last complete counts, and that the failed sample is logged.
func TestRunGaugeCollectorsDiscardsLateSample(t *testing.T) {
	kind := int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION)
	normal := int16(sandrunv1.Priority_PRIORITY_NORMAL)
	linux := int16(sandrunv1.GuestOs_GUEST_OS_LINUX)
	request := [3]string{"DEV_SESSION", "NORMAL", "QUEUED"}
	runner := [3]string{"DEV_SESSION", "LINUX", "WARM"}
	const interval = 20 * time.Millisecond

	for _, late := range []string{requestGaugeQuery, runnerGaugeQuery} {
		t.Run(map[string]string{requestGaugeQuery: "requests late", runnerGaugeQuery: "runners late"}[late], func(t *testing.T) {
			var lateCalls, lateEnded atomic.Int64
			query := func(ctx context.Context, sql string, _ ...any) (pgx.Rows, error) {
				if sql == late {
					if lateCalls.Add(1) == 1 {
						return gaugeFixtureRows(sql, kind, normal, linux, 1), nil
					}
					// Finish after the deadline but report success.
					<-ctx.Done()
					lateEnded.Add(1)
					return gaugeFixtureRows(sql, kind, normal, linux, 99), nil
				}
				return gaugeFixtureRows(sql, kind, normal, linux, 5), nil
			}

			var logs syncBuffer
			var published atomic.Pointer[workGaugeSnapshot]
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() {
				done <- runGaugeCollectors(ctx, query, slog.New(slog.NewTextHandler(&logs, nil)), interval, &published)
			}()

			deadline := time.Now().Add(10 * time.Second)
			for lateEnded.Load() < 2 || !strings.Contains(logs.String(), "work_gauge_sample_failed") {
				if time.Now().After(deadline) {
					t.Fatalf("late queries ended = %d, logs = %q; want two ended late queries and a failed-sample log", lateEnded.Load(), logs.String())
				}
				time.Sleep(time.Millisecond)
			}
			snapshot := published.Load()
			got := snapshot.runners[runner]
			if late == requestGaugeQuery {
				got = snapshot.requests[request]
			}
			if got != 1 {
				t.Fatalf("late gauge = %d, want last complete count 1", got)
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("runGaugeCollectors() = %v, want context.Canceled", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("collectors did not retire on lease loss")
			}
		})
	}
}

// syncBuffer is a log sink that the collector goroutines and the test can use
// concurrently.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func gaugeFixtureRows(sql string, kind, priority, guest int16, count int64) *gaugeRows {
	if sql == requestGaugeQuery {
		return &gaugeRows{data: []gaugeRow{{kind, priority, int16(reqQueued), count}}}
	}
	return &gaugeRows{data: []gaugeRow{{kind, guest, int16(runWarm), count}}}
}
