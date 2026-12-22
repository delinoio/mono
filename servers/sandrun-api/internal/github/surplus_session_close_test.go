// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"bytes"
	"context"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

// terminateStall controls the Terminate writes of dedicated sessions. A
// stalled write returns only when the connection deadline passes or the
// connection closes, like a write to a socket whose send buffer is full.
type terminateStall struct {
	t         *testing.T
	terminate []byte
	armed     atomic.Bool
	// onStall runs when a stalled write starts.
	onStall func()
	written atomic.Int32
	stalled atomic.Int32
	// release frees stalled writes at the end of the test.
	release chan struct{}
}

type stalledTerminateConn struct {
	net.Conn
	stall  *terminateStall
	mu     sync.Mutex
	expiry time.Time
	// changed closes when the deadline changes or the connection closes.
	changed chan struct{}
	closed  bool
}

func (c *stalledTerminateConn) Write(p []byte) (int, error) {
	if !bytes.Equal(p, c.stall.terminate) {
		return c.Conn.Write(p)
	}
	if !c.stall.armed.Load() {
		c.stall.written.Add(1)
		return c.Conn.Write(p)
	}
	c.stall.stalled.Add(1)
	if c.stall.onStall != nil {
		c.stall.onStall()
	}
	for {
		c.mu.Lock()
		expiry, changed, closed := c.expiry, c.changed, c.closed
		c.mu.Unlock()
		if closed {
			return 0, net.ErrClosed
		}
		var expired <-chan time.Time
		if !expiry.IsZero() {
			expired = time.After(time.Until(expiry))
		}
		select {
		case <-expired:
			return 0, os.ErrDeadlineExceeded
		case <-changed:
		case <-c.stall.release:
			return 0, net.ErrClosed
		}
	}
}

func (c *stalledTerminateConn) update(change func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change()
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *stalledTerminateConn) SetDeadline(t time.Time) error {
	c.update(func() { c.expiry = t })
	return c.Conn.SetDeadline(t)
}

func (c *stalledTerminateConn) SetWriteDeadline(t time.Time) error {
	c.update(func() { c.expiry = t })
	return c.Conn.SetWriteDeadline(t)
}

func (c *stalledTerminateConn) Close() error {
	c.update(func() { c.closed = true })
	return c.Conn.Close()
}

// withTerminateStall routes the dedicated sessions of the application through
// stall. Pooled connections keep their ordinary dialer.
func withTerminateStall(stall *terminateStall) func(*app.Options) {
	return func(o *app.Options) {
		t := stall.t
		cfg := o.DB.Pool.Config()
		if cfg.ConnConfig.TLSConfig != nil {
			t.Skip("the fixture reads the Terminate message and needs a test database without TLS")
		}
		plain := cfg.ConnConfig.DialFunc
		cfg.BeforeConnect = func(_ context.Context, conn *pgx.ConnConfig) error {
			conn.DialFunc = plain
			return nil
		}
		cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := plain(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return &stalledTerminateConn{Conn: conn, stall: stall, changed: make(chan struct{})}, nil
		}
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	}
}

func TestSurplusSessionClose(t *testing.T) {
	t.Parallel()
	const closeBudget = time.Second
	for _, tc := range []struct {
		name    string
		stalled bool
	}{
		{name: "releases the worker lock"},
		{name: "bounds a stalled Terminate write after the check context ends", stalled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			terminate, err := (&pgproto3.Terminate{}).Encode(nil)
			if err != nil {
				t.Fatal(err)
			}
			stall := &terminateStall{t: t, terminate: terminate, release: make(chan struct{})}
			w := newGHWorld(t, worldOpts{manualDispatch: true, surplusCloseTimeout: closeBudget}, withTerminateStall(stall))
			w.link(t, 501, "acme")
			w.createProfile(t, ghProfile("linux", 0))
			w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
			if got := surplusPendingProfiles(t, w); len(got) != 1 {
				t.Fatalf("pending pools before the pass = %d, want 1", len(got))
			}

			// Cancel the pass, which ends the check context, as soon as the
			// close writes Terminate.
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var started atomic.Pointer[time.Time]
			stall.onStall = func() {
				now := time.Now()
				started.Store(&now)
				cancel()
			}
			stall.armed.Store(tc.stalled)
			before := stall.written.Load()
			done := make(chan struct{})
			go func() {
				defer close(done)
				w.l.GitHub.CheckSurplusOnce(ctx)
			}()
			t.Cleanup(func() {
				close(stall.release)
				<-done
			})
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatalf("the pass did not return; stalled Terminate writes = %d", stall.stalled.Load())
			}

			if tc.stalled {
				if got := stall.stalled.Load(); got != 1 {
					t.Fatalf("stalled Terminate writes = %d, want 1", got)
				}
				// The canceled pass must not cut the close budget short.
				if got := time.Since(*started.Load()); got < closeBudget {
					t.Fatalf("the close ended after %v, want its own %v budget", got, closeBudget)
				}
				if !strings.Contains(w.env.Logs.String(), "github_surplus_session_close_timed_out") {
					t.Fatal("the timed out close was not logged")
				}
			} else if got := stall.written.Load() - before; got != 1 {
				t.Fatalf("Terminate writes = %d, want 1", got)
			}
			if got := surplusPendingProfiles(t, w); len(got) != 0 {
				t.Fatalf("pending pools after the pass = %d, want the check acknowledged", len(got))
			}
			eventually(t, "the worker lock released", func() bool {
				var held int
				if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory'
					AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&held); err != nil {
					t.Fatal(err)
				}
				return held == 0
			})
		})
	}
}
