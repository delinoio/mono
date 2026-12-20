// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

// TestRunGaugeCollectorsIndependentQueries holds one aggregate's query pending
// and expects the other aggregate to publish fresh counts while that query is
// still pending. A collector that samples the aggregates one after the other
// cannot publish while the held query is pending, so it fails this fixture.
func TestRunGaugeCollectorsIndependentQueries(t *testing.T) {
	kind := int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION)
	normal := int16(sandrunv1.Priority_PRIORITY_NORMAL)
	linux := int16(sandrunv1.GuestOs_GUEST_OS_LINUX)
	request := [3]string{"DEV_SESSION", "NORMAL", "QUEUED"}
	runner := [3]string{"DEV_SESSION", "LINUX", "WARM"}
	const interval = 20 * time.Millisecond
	const fixtureDeadline = 10 * time.Second

	for _, held := range []string{requestGaugeQuery, runnerGaugeQuery} {
		t.Run(map[string]string{requestGaugeQuery: "requests held", runnerGaugeQuery: "runners held"}[held], func(t *testing.T) {
			var calls, heldEnded atomic.Int64
			// armed makes the held aggregate's next query pending. The test sets
			// it only after the held aggregate published a complete sample. A
			// query count cannot stand in for that: a sample is discarded when it
			// completes after its own deadline, which a starved goroutine can
			// cause even for the first query.
			var armed, heldPending atomic.Bool
			var fresh atomic.Int64 // sequence number returned to the free aggregate
			// release ends the held query. The test closes it only after the free
			// aggregate has published while the held query was still pending.
			release := make(chan struct{})
			var releaseOnce sync.Once
			releaseHeld := func() { releaseOnce.Do(func() { close(release) }) }
			pending := make(chan struct{})    // closed when the held query is pending
			expired := make(chan struct{})    // closed when the held query saw its own deadline pass
			heldResult := make(chan error, 1) // context error that the held query saw at release
			query := func(ctx context.Context, sql string, _ ...any) (pgx.Rows, error) {
				calls.Add(1)
				if sql == held {
					if !armed.Load() {
						// Complete samples, so that a last complete sample exists.
						return gaugeFixtureRows(sql, kind, normal, linux, 1), nil
					}
					if !heldPending.CompareAndSwap(false, true) {
						<-ctx.Done()
						return nil, ctx.Err()
					}
					// Stay pending past the query's own deadline, as a driver
					// that ignores its context would, until the test releases it.
					// The query observes the deadline through ctx.Done() and not
					// through elapsed time: the context records its expiry when its
					// timer runs, which can be later than the deadline on a loaded
					// machine, and the test must release the query only after
					// that record exists.
					close(pending)
					<-ctx.Done()
					close(expired)
					<-release
					heldEnded.Add(1)
					ctxErr := ctx.Err()
					heldResult <- ctxErr
					return nil, errors.Join(errors.New("held query released"), ctxErr)
				}
				return gaugeFixtureRows(sql, kind, normal, linux, fresh.Add(1)+1), nil
			}

			var published atomic.Pointer[workGaugeSnapshot]
			ctx, cancel := context.WithCancel(t.Context())
			finished := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				defer close(finished)
				done <- runGaugeCollectors(ctx, query, slog.New(slog.NewTextHandler(io.Discard, nil)), interval, &published)
			}()
			// Release the held query and join the collectors even when the test
			// fails, so that no goroutine outlives it.
			t.Cleanup(func() {
				releaseHeld()
				cancel()
				select {
				case <-finished:
				case <-time.After(fixtureDeadline):
					t.Error("collectors did not stop after cleanup")
				}
			})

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

			deadline := time.Now().Add(fixtureDeadline)
			// Arm the held query only once its aggregate published a complete sample.
			for s := published.Load(); s == nil || heldCount(s) != 1; s = published.Load() {
				if time.Now().After(deadline) {
					t.Fatal("held aggregate did not publish a complete sample")
				}
				time.Sleep(time.Millisecond)
			}
			armed.Store(true)
			select {
			case <-pending:
			case <-time.After(fixtureDeadline):
				t.Fatal("held query did not become pending")
			}
			// The held query outlives its own deadline. Wait for the query to see
			// that deadline: the number of fresh samples that the free gauge
			// published cannot stand in for it, because two samples can be less
			// than one interval apart, and a context can lag behind its deadline.
			select {
			case <-expired:
			case <-time.After(fixtureDeadline):
				t.Fatal("held query did not reach its own deadline")
			}
			// Fresh samples are counted from the moment the held query has
			// passed its deadline, and only while it has not ended.
			var seen int64
			if s := published.Load(); s != nil {
				seen = freeCount(s)
			}
			updates := 0
			for updates < 2 {
				if time.Now().After(deadline) {
					t.Fatalf("fresh free gauge updates = %d while the held query was pending, want 2", updates)
				}
				if s := published.Load(); s != nil && freeCount(s) > seen {
					seen = freeCount(s)
					updates++
				}
				if heldEnded.Load() != 0 {
					t.Fatal("held query ended before the free gauge published a fresh sample")
				}
				time.Sleep(time.Millisecond)
			}
			if heldEnded.Load() != 0 {
				t.Fatal("held query ended before it was released")
			}

			// Release the pending query. Its own deadline passed before the free
			// aggregate published, and the delayed gauge kept its last complete counts.
			releaseHeld()
			select {
			case ctxErr := <-heldResult:
				if !errors.Is(ctxErr, context.DeadlineExceeded) {
					t.Fatalf("held query context error = %v, want its own deadline to have passed", ctxErr)
				}
			case <-time.After(fixtureDeadline):
				t.Fatal("released held query did not end")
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
			case <-time.After(fixtureDeadline):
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

// gaugeFixtureDeadline bounds every wait in the lease-loss fixture, so that a
// collector that misbehaves fails the test instead of hanging until the package
// timeout.
const gaugeFixtureDeadline = 10 * time.Second

// awaitGaugeQueryStart waits until the selected query has started. It fails
// when the collectors return first or when the timeout passes, so a collector
// that never calls the selected query is reported at the fixture deadline.
func awaitGaugeQueryStart(started <-chan struct{}, done <-chan error, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-started:
		return nil
	case err := <-done:
		return fmt.Errorf("collectors returned (%v) before the selected query started", err)
	case <-timer.C:
		return fmt.Errorf("selected query did not start within %v", timeout)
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
			finished := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				defer close(finished)
				done <- runGaugeCollectors(ctx, query, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour, &published)
			}()
			// Stop and join the collectors even when the fixture fails.
			t.Cleanup(func() {
				cancel()
				select {
				case <-finished:
				case <-time.After(gaugeFixtureDeadline):
					t.Error("collectors did not stop after cleanup")
				}
			})
			if err := awaitGaugeQueryStart(started, done, gaugeFixtureDeadline); err != nil {
				t.Fatal(err)
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("runGaugeCollectors() = %v, want context.Canceled", err)
				}
			case <-time.After(gaugeFixtureDeadline):
				t.Fatal("pending query outlived lease loss")
			}
		})
	}
}

// TestAwaitGaugeQueryStart checks the failure modes of the lease-loss
// fixture: a collector that never calls the selected query is reported at the
// deadline, and collectors that return early are reported at once.
func TestAwaitGaugeQueryStart(t *testing.T) {
	t.Run("never started", func(t *testing.T) {
		// A stub query that skips the selected query: no query ever blocks.
		var published atomic.Pointer[workGaugeSnapshot]
		ctx, cancel := context.WithCancel(t.Context())
		finished := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			defer close(finished)
			done <- runGaugeCollectors(ctx, func(context.Context, string, ...any) (pgx.Rows, error) {
				return &gaugeRows{}, nil
			}, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour, &published)
		}()
		t.Cleanup(func() {
			cancel()
			<-finished
		})
		began := time.Now()
		err := awaitGaugeQueryStart(make(chan struct{}), done, 50*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "did not start") {
			t.Fatalf("awaitGaugeQueryStart() = %v, want a start timeout error", err)
		}
		if elapsed := time.Since(began); elapsed > gaugeFixtureDeadline {
			t.Fatalf("start timeout reported after %v, want within the fixture deadline", elapsed)
		}
	})
	t.Run("collectors returned", func(t *testing.T) {
		done := make(chan error, 1)
		done <- context.Canceled
		err := awaitGaugeQueryStart(make(chan struct{}), done, gaugeFixtureDeadline)
		if err == nil || !strings.Contains(err.Error(), "before the selected query started") {
			t.Fatalf("awaitGaugeQueryStart() = %v, want an early return error", err)
		}
	})
	t.Run("started", func(t *testing.T) {
		started := make(chan struct{}, 1)
		started <- struct{}{}
		if err := awaitGaugeQueryStart(started, make(chan error), gaugeFixtureDeadline); err != nil {
			t.Fatalf("awaitGaugeQueryStart() = %v, want nil", err)
		}
	})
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
