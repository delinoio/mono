// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The injected lookup and dial functions replace the network, so this host
// name is never resolved.
const trackerTestURL = "postgres://ownsand:fixture-password@db.invalid:5432/ownsand?sslmode=disable&connect_timeout=60"

// stallStage selects the step of a connection attempt that blocks.
type stallStage string

const (
	stallLookup stallStage = "lookup"
	stallDial   stallStage = "dial"
)

// blockingEndpoint injects lookup and dial functions of which one blocks
// until its context ends, like an unresponsive resolver or a dial to an
// unroutable address. It counts the calls that entered and returned.
type blockingEndpoint struct {
	entered  atomic.Int32
	returned atomic.Int32
	// entry receives one value per call that blocks.
	entry chan struct{}
}

func newBlockingEndpoint() *blockingEndpoint {
	return &blockingEndpoint{entry: make(chan struct{}, 64)}
}

func (e *blockingEndpoint) block(ctx context.Context) error {
	e.entered.Add(1)
	e.entry <- struct{}{}
	<-ctx.Done()
	e.returned.Add(1)
	return ctx.Err()
}

// install replaces the lookup or the dial function of cfg.
func (e *blockingEndpoint) install(t *testing.T, cfg *pgxpool.Config, stage stallStage) {
	t.Helper()
	lookupAddr := func(context.Context, string) ([]string, error) { return []string{"127.0.0.1"}, nil }
	switch stage {
	case stallLookup:
		cfg.ConnConfig.LookupFunc = func(ctx context.Context, _ string) ([]string, error) {
			return nil, e.block(ctx)
		}
	case stallDial:
		cfg.ConnConfig.LookupFunc = lookupAddr
		cfg.ConnConfig.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return nil, e.block(ctx)
		}
	default:
		t.Fatalf("unknown stage %q", stage)
	}
}

func (e *blockingEndpoint) waitEntered(t *testing.T, n int) {
	t.Helper()
	for range n {
		select {
		case <-e.entry:
		case <-time.After(10 * time.Second):
			t.Fatalf("only %d of %d lookups or dials started", e.entered.Load(), n)
		}
	}
}

func trackerTestConfig(t *testing.T, params string) *pgxpool.Config {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(trackerTestURL + "&" + params)
	if err != nil {
		t.Fatal("parse the fixture url failed")
	}
	return cfg
}

// Close and a failed startup must end a lookup or dial that has no deadline of
// its own within the connect timeout of 60 seconds.
const trackerBound = 10 * time.Second

func TestOpenPoolFailureCancelsStalledLookupAndDial(t *testing.T) {
	t.Parallel()
	for _, stage := range []stallStage{stallLookup, stallDial} {
		for _, params := range []string{"pool_min_conns=1", "pool_min_idle_conns=1"} {
			t.Run(string(stage)+"/"+params, func(t *testing.T) {
				t.Parallel()
				endpoint := newBlockingEndpoint()
				cfg := trackerTestConfig(t, params)
				endpoint.install(t, cfg, stage)

				// The ping fails with this deadline; the preconnect of the
				// pool does not see it.
				ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
				defer cancel()
				start := time.Now()
				pool, dials, err := openPool(ctx, cfg, "database")
				if err == nil {
					pool.Close()
					dials.abort()
					t.Fatal("openPool succeeded against a stalled endpoint")
				}
				if elapsed := time.Since(start); elapsed > trackerBound {
					t.Fatalf("openPool returned after %v, want under %v", elapsed, trackerBound)
				}
				// pool.Close waits for the constructors, so every attempt
				// has ended, including the preconnect.
				if entered, returned := endpoint.entered.Load(), endpoint.returned.Load(); entered < 2 || returned != entered {
					t.Fatalf("attempts entered = %d, returned = %d, want the preconnect and the ping, all returned", entered, returned)
				}
			})
		}
	}
}

func TestCloseCancelsStalledLookupAndDialOfBothPools(t *testing.T) {
	t.Parallel()
	for _, stage := range []stallStage{stallLookup, stallDial} {
		for _, params := range []string{"pool_min_conns=1", "pool_min_idle_conns=1"} {
			t.Run(string(stage)+"/"+params, func(t *testing.T) {
				t.Parallel()
				requestEndpoint, sessionEndpoint := newBlockingEndpoint(), newBlockingEndpoint()
				open := func(endpoint *blockingEndpoint) (*pgxpool.Pool, *dialTracker) {
					cfg := trackerTestConfig(t, params)
					endpoint.install(t, cfg, stage)
					tracker := trackPoolDials(cfg)
					// NewWithConfig starts the preconnect and does not ping.
					pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
					if err != nil {
						t.Fatal("open the pool failed")
					}
					return pool, tracker
				}
				pool, dials := open(requestEndpoint)
				session, sessionDials := open(sessionEndpoint)
				database := &DB{Pool: pool, session: session, dials: dials, sessionDials: sessionDials}
				requestEndpoint.waitEntered(t, 1)
				sessionEndpoint.waitEntered(t, 1)

				start := time.Now()
				database.Close()
				if elapsed := time.Since(start); elapsed > trackerBound {
					t.Fatalf("Close returned after %v, want under %v", elapsed, trackerBound)
				}
				for name, endpoint := range map[string]*blockingEndpoint{"request": requestEndpoint, "session": sessionEndpoint} {
					if entered, returned := endpoint.entered.Load(), endpoint.returned.Load(); returned != entered {
						t.Errorf("%s pool attempts entered = %d, returned = %d", name, entered, returned)
					}
				}
			})
		}
	}
}

func TestAbortedTrackerRefusesNewLookupAndDial(t *testing.T) {
	t.Parallel()
	var innerCalls atomic.Int32
	cfg := trackerTestConfig(t, "pool_min_conns=0")
	cfg.ConnConfig.LookupFunc = func(context.Context, string) ([]string, error) {
		innerCalls.Add(1)
		return []string{"127.0.0.1"}, nil
	}
	cfg.ConnConfig.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		innerCalls.Add(1)
		server, client := net.Pipe()
		t.Cleanup(func() { _ = server.Close() })
		return client, nil
	}
	tracker := trackPoolDials(cfg)

	// Before the abort both functions pass through.
	if _, err := cfg.ConnConfig.LookupFunc(t.Context(), "db.invalid"); err != nil {
		t.Fatalf("lookup before abort: %v", err)
	}
	conn, err := cfg.ConnConfig.DialFunc(t.Context(), "tcp", "127.0.0.1:5432")
	if err != nil {
		t.Fatalf("dial before abort: %v", err)
	}
	_ = conn.Close()
	if got := innerCalls.Load(); got != 2 {
		t.Fatalf("inner calls before abort = %d, want 2", got)
	}

	tracker.abort()
	tracker.abort() // abort is idempotent.
	if _, err := cfg.ConnConfig.LookupFunc(t.Context(), "db.invalid"); !errors.Is(err, errDialAborted) {
		t.Fatalf("lookup after abort error = %v, want %v", err, errDialAborted)
	}
	if _, err := cfg.ConnConfig.DialFunc(t.Context(), "tcp", "127.0.0.1:5432"); !errors.Is(err, errDialAborted) {
		t.Fatalf("dial after abort error = %v, want %v", err, errDialAborted)
	}
	if got := innerCalls.Load(); got != 2 {
		t.Fatalf("inner calls after abort = %d, want 2: no new lookup or dial may start", got)
	}
}

func TestSocketReturnedDuringConcurrentShutdownIsClosed(t *testing.T) {
	t.Parallel()
	cfg := trackerTestConfig(t, "pool_min_conns=0")
	entered := make(chan struct{})
	release := make(chan struct{})
	peer := make(chan net.Conn, 1)
	// This dial function ignores its context, like a dialer that completes
	// the connection just as the shutdown starts.
	cfg.ConnConfig.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		close(entered)
		<-release
		server, client := net.Pipe()
		peer <- server
		return client, nil
	}
	tracker := trackPoolDials(cfg)

	type result struct {
		conn net.Conn
		err  error
	}
	done := make(chan result, 1)
	go func() {
		conn, err := cfg.ConnConfig.DialFunc(t.Context(), "tcp", "127.0.0.1:5432")
		done <- result{conn, err}
	}()
	<-entered
	tracker.abort()
	close(release)

	res := <-done
	if !errors.Is(res.err, errDialAborted) || res.conn != nil {
		t.Fatalf("dial = %v, %v, want a nil connection and %v", res.conn, res.err, errDialAborted)
	}
	server := <-peer
	defer func() { _ = server.Close() }()
	// The tracker closed its end of the socket, so the peer reads EOF.
	_ = server.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := server.Read(make([]byte, 1)); err == nil || errors.Is(err, context.DeadlineExceeded) || isTimeout(err) {
		t.Fatalf("peer read error = %v, want the socket closed", err)
	}
}

func isTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func TestTrackedLookupAndDialKeepCallerContext(t *testing.T) {
	t.Parallel()
	type ctxKey struct{}
	var lookupCtx, dialCtx context.Context
	cfg := trackerTestConfig(t, "pool_min_conns=0")
	cfg.ConnConfig.LookupFunc = func(ctx context.Context, _ string) ([]string, error) {
		lookupCtx = ctx
		return []string{"127.0.0.1"}, nil
	}
	cfg.ConnConfig.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
		dialCtx = ctx
		return nil, errors.New("fixture dial failure")
	}
	tracker := trackPoolDials(cfg)
	defer tracker.abort()

	deadline := time.Now().Add(time.Hour)
	ctx, cancel := context.WithDeadline(context.WithValue(t.Context(), ctxKey{}, "value"), deadline)
	defer cancel()
	if _, err := cfg.ConnConfig.LookupFunc(ctx, "db.invalid"); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ConnConfig.DialFunc(ctx, "tcp", "127.0.0.1:5432"); err == nil || errors.Is(err, errDialAborted) {
		t.Fatalf("dial error = %v, want the dial failure unchanged", err)
	}
	for name, got := range map[string]context.Context{"lookup": lookupCtx, "dial": dialCtx} {
		if d, ok := got.Deadline(); !ok || !d.Equal(deadline) {
			t.Errorf("%s deadline = %v, %v, want the caller deadline", name, d, ok)
		}
		if got.Value(ctxKey{}) != "value" {
			t.Errorf("%s lost the caller context values", name)
		}
	}
}

func TestTrackedLookupFollowsCallerCancellation(t *testing.T) {
	t.Parallel()
	endpoint := newBlockingEndpoint()
	cfg := trackerTestConfig(t, "pool_min_conns=0")
	endpoint.install(t, cfg, stallLookup)
	tracker := trackPoolDials(cfg)
	defer tracker.abort()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := cfg.ConnConfig.LookupFunc(ctx, "db.invalid")
		done <- err
	}()
	endpoint.waitEntered(t, 1)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || errors.Is(err, errDialAborted) {
			t.Fatalf("lookup error = %v, want the caller cancellation, not the tracker abort", err)
		}
	case <-time.After(trackerBound):
		t.Fatal("lookup did not follow the caller cancellation")
	}
}
