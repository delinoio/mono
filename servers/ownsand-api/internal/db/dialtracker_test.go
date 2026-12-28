// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/internal/dialtrack"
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
					dials.Abort()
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
				open := func(endpoint *blockingEndpoint) (*pgxpool.Pool, *dialtrack.Tracker) {
					cfg := trackerTestConfig(t, params)
					endpoint.install(t, cfg, stage)
					tracker := dialtrack.Track(cfg)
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
