// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type ctxKey struct{}

// stubResult is what a stubbed network hook observed in its context.
type stubResult struct {
	err      error
	cause    error
	deadline bool
}

// TestClosePoolCancelsPendingLookupAndDial opens a real pgxpool with one
// initial preconnect, blocks the lookup or the dial of that preconnect until
// its context ends and closes the tracker and the pool. The hook has to see
// the cancellation, and Close has to return long before the connect timeout.
func TestClosePoolCancelsPendingLookupAndDial(t *testing.T) {
	t.Parallel()
	const bound = 10 * time.Second
	for _, hook := range []string{"lookup", "dial"} {
		for _, minimum := range []string{"pool_min_conns=1", "pool_min_idle_conns=1"} {
			t.Run(hook+"/"+minimum, func(t *testing.T) {
				t.Parallel()
				cfg, err := pgxpool.ParseConfig("postgres://sandrun:fixture-password@db.invalid:5432/sandrun?sslmode=disable&connect_timeout=60&" + minimum)
				if err != nil {
					t.Fatal(err)
				}
				entered := make(chan struct{}, 4)
				observed := make(chan stubResult, 4)
				// The cleanup gate keeps a failing test from leaking a blocked hook.
				gate := make(chan struct{})
				t.Cleanup(func() { close(gate) })
				block := func(ctx context.Context) {
					entered <- struct{}{}
					select {
					case <-ctx.Done():
						_, hasDeadline := ctx.Deadline()
						observed <- stubResult{err: ctx.Err(), cause: context.Cause(ctx), deadline: hasDeadline}
					case <-gate:
					}
				}
				switch hook {
				case "lookup":
					cfg.ConnConfig.LookupFunc = func(ctx context.Context, host string) ([]string, error) {
						block(ctx)
						return nil, ctx.Err()
					}
				case "dial":
					cfg.ConnConfig.LookupFunc = func(context.Context, string) ([]string, error) {
						return []string{"127.0.0.1"}, nil
					}
					cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
						block(ctx)
						return nil, ctx.Err()
					}
				}
				tracker := trackPoolDials(cfg)
				pool, err := pgxpool.NewWithConfig(context.WithValue(t.Context(), ctxKey{}, "kept"), cfg)
				if err != nil {
					t.Fatal(err)
				}
				select {
				case <-entered:
				case <-time.After(bound):
					t.Fatalf("the preconnect never entered the %s hook", hook)
				}

				closed := make(chan struct{})
				start := time.Now()
				go func() {
					tracker.abort()
					pool.Close()
					close(closed)
				}()
				select {
				case <-closed:
				case <-time.After(bound):
					t.Fatalf("Close still waits for the pending %s after %v", hook, time.Since(start))
				}
				select {
				case got := <-observed:
					if !errors.Is(got.err, context.Canceled) {
						t.Errorf("context error = %v, want cancellation", got.err)
					}
					if !errors.Is(got.cause, errDialAborted) {
						t.Errorf("cancellation cause = %v, want errDialAborted", got.cause)
					}
					// pgxpool derives the preconnect context from its own
					// background context with a timeout, so only the deadline
					// can be required here.
					if !got.deadline {
						t.Error("the hook context lost the deadline of its caller")
					}
				default:
					t.Errorf("the %s hook did not observe the cancellation", hook)
				}
			})
		}
	}
}

func TestDialTrackerRefusesLookupAndDialAfterAbort(t *testing.T) {
	t.Parallel()
	cfg, err := pgxpool.ParseConfig("postgres://sandrun:fixture-password@db.invalid:5432/sandrun?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	tracker := trackPoolDials(cfg)
	tracker.abort()
	tracker.abort() // abort is idempotent.
	if _, err := cfg.ConnConfig.LookupFunc(t.Context(), "db.invalid"); !errors.Is(err, errDialAborted) {
		t.Errorf("lookup error = %v, want errDialAborted", err)
	}
	if _, err := cfg.ConnConfig.DialFunc(t.Context(), "tcp", "127.0.0.1:1"); !errors.Is(err, errDialAborted) {
		t.Errorf("dial error = %v, want errDialAborted", err)
	}
}

// TestDialTrackerKeepsCallerContext checks that the derived context of a
// lookup and a dial keeps the values and the deadline of the caller and
// follows the cancellation of the caller.
func TestDialTrackerKeepsCallerContext(t *testing.T) {
	t.Parallel()
	cfg, err := pgxpool.ParseConfig("postgres://sandrun:fixture-password@db.invalid:5432/sandrun?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	var lookupCtx, dialCtx context.Context
	cfg.ConnConfig.LookupFunc = func(ctx context.Context, _ string) ([]string, error) {
		lookupCtx = ctx
		return nil, errors.New("stub lookup")
	}
	cfg.ConnConfig.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
		dialCtx = ctx
		return nil, errors.New("stub dial")
	}
	trackPoolDials(cfg)

	deadline := time.Now().Add(time.Hour)
	parent, cancel := context.WithDeadline(context.WithValue(t.Context(), ctxKey{}, "kept"), deadline)
	_, _ = cfg.ConnConfig.LookupFunc(parent, "db.invalid")
	_, _ = cfg.ConnConfig.DialFunc(parent, "tcp", "127.0.0.1:1")
	for name, ctx := range map[string]context.Context{"lookup": lookupCtx, "dial": dialCtx} {
		if ctx.Value(ctxKey{}) != "kept" {
			t.Errorf("%s context lost the caller value", name)
		}
		if got, ok := ctx.Deadline(); !ok || !got.Equal(deadline) {
			t.Errorf("%s deadline = %v, %v, want %v", name, got, ok, deadline)
		}
		// The derived context is released after the call returns.
		if ctx.Err() == nil {
			t.Errorf("%s context was not released after the call", name)
		}
	}
	cancel()
}
