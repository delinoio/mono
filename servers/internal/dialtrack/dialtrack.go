// SPDX-License-Identifier: FSL-1.1-ALv2

// Package dialtrack aborts the connection attempts of a pgx pool that have
// not finished their PostgreSQL handshake. pgxpool starts the connections of
// its configured minimums with a context that the caller cannot cancel, and
// closing a pool waits for them, so a stalled name resolver or database
// endpoint would hold the process for the connect timeout.
package dialtrack

import (
	"context"
	"errors"
	"net"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrAborted is the error of a lookup or dial that the abort of its Tracker
// ended or refused. It is also the cancellation cause of the context that a
// running lookup or dial received.
var ErrAborted = errors.New("database pool closed while connecting")

// Tracker tracks the lookups, dials and connections of a pool that have not
// finished their PostgreSQL handshake. Create it with Track.
type Tracker struct {
	mu      sync.Mutex
	aborted bool
	pending map[*trackedConn]struct{}
	// abortCtx ends when the tracker aborts, so that running lookups and
	// dials end too.
	abortCtx    context.Context
	cancelAbort context.CancelFunc
}

// Track wraps the lookup function, the dial function and the AfterConnect hook
// of cfg. The pool configuration is changed in place; copies of cfg.ConnConfig
// made before the call stay untracked. Call it before pgxpool.NewWithConfig,
// and call Abort when the pool fails to start and before it closes.
func Track(cfg *pgxpool.Config) *Tracker {
	t := &Tracker{pending: make(map[*trackedConn]struct{})}
	t.abortCtx, t.cancelAbort = context.WithCancel(context.Background())
	lookup := cfg.ConnConfig.LookupFunc
	if lookup == nil {
		lookup = net.DefaultResolver.LookupHost
	}
	cfg.ConnConfig.LookupFunc = func(ctx context.Context, host string) ([]string, error) {
		if t.isAborted() {
			return nil, ErrAborted
		}
		ctx, release := t.withAbort(ctx)
		defer release()
		addrs, err := lookup(ctx, host)
		if err != nil && t.isAborted() {
			return nil, ErrAborted
		}
		return addrs, err
	}
	dial := cfg.ConnConfig.DialFunc
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if t.isAborted() {
			return nil, ErrAborted
		}
		dialCtx, release := t.withAbort(ctx)
		defer release()
		conn, err := dial(dialCtx, network, addr)
		if err != nil {
			if t.isAborted() {
				return nil, ErrAborted
			}
			return nil, err
		}
		tc := &trackedConn{Conn: conn, tracker: t}
		t.mu.Lock()
		if t.aborted {
			t.mu.Unlock()
			_ = conn.Close()
			return nil, ErrAborted
		}
		t.pending[tc] = struct{}{}
		t.mu.Unlock()
		return tc, nil
	}
	afterConnect := cfg.AfterConnect
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		// The handshake is complete: the connection is no longer aborted.
		var raw net.Conn = conn.PgConn().Conn()
		for {
			if tc, ok := raw.(*trackedConn); ok {
				t.settle(tc)
				break
			}
			inner, ok := raw.(interface{ NetConn() net.Conn })
			if !ok {
				break
			}
			raw = inner.NetConn()
		}
		if afterConnect != nil {
			return afterConnect(ctx, conn)
		}
		return nil
	}
	return t
}

// Abort cancels the lookups and dials that are still running, closes the
// connections that are still connecting and makes later lookups and dials
// fail. Established connections are not affected. It is safe to call more than
// once and on a nil Tracker.
func (t *Tracker) Abort() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.aborted = true
	t.cancelAbort()
	pending := t.pending
	t.pending = make(map[*trackedConn]struct{})
	t.mu.Unlock()
	for tc := range pending {
		_ = tc.Conn.Close()
	}
}

// withAbort returns a context that ends when ctx ends or when the tracker
// aborts, and the function that releases it. The context keeps the deadline
// and the values of ctx.
func (t *Tracker) withAbort(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(t.abortCtx, func() { cancel(ErrAborted) })
	return ctx, func() {
		stop()
		cancel(nil)
	}
}

func (t *Tracker) isAborted() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.aborted
}

func (t *Tracker) settle(tc *trackedConn) {
	t.mu.Lock()
	delete(t.pending, tc)
	t.mu.Unlock()
}

type trackedConn struct {
	net.Conn
	tracker *Tracker
}

func (c *trackedConn) Close() error {
	c.tracker.settle(c)
	return c.Conn.Close()
}
