// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtest

import (
	"bytes"
	"context"
	"net"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5/pgxpool"
)

// CommitFaultMode selects what CommitFault does to the COMMIT of a marked
// transaction.
type CommitFaultMode int32

const (
	// CommitFaultOff injects nothing.
	CommitFaultOff CommitFaultMode = iota
	// CommitFaultLoseReply lets PostgreSQL run the COMMIT and then drops the
	// connection before the client reads the reply, so the transaction is
	// durable but the client sees a connection error.
	CommitFaultLoseReply
	// CommitFaultDropBeforeCommit drops the connection before the COMMIT
	// reaches PostgreSQL, so the server aborts the transaction and the client
	// sees a connection error.
	CommitFaultDropBeforeCommit
	// CommitFaultDropAfterSend sends the COMMIT to PostgreSQL and drops the
	// connection at once, without waiting for the reply. PostgreSQL keeps
	// running the COMMIT, so a COMMIT that waits (for example in a deferred
	// trigger that waits for a lock) stays in progress after the client has
	// failed, and the transaction commits when the wait ends. The fault also
	// discards the cancel request that pgx sends when it closes a failed
	// connection, as a client whose network failed could not deliver it.
	CommitFaultDropAfterSend
)

// CommitFault injects a lost COMMIT reply into pooled connections. It selects
// the transaction by a marker: the server sends a NOTICE that contains the
// marker text (for example from a trigger that runs RAISE NOTICE) while the
// transaction is open. The fault fires once, on the first marked COMMIT after
// Arm, and then disarms. Only test fixtures use it.
type CommitFault struct {
	marker []byte
	mode   atomic.Int32
	fired  atomic.Int32
	// swallowCancel makes connections discard cancel requests; see
	// CommitFaultDropAfterSend.
	swallowCancel atomic.Bool
}

// NewCommitFault returns a disarmed fault for transactions whose server
// messages contain marker.
func NewCommitFault(marker string) *CommitFault { return &CommitFault{marker: []byte(marker)} }

// Arm makes the next marked COMMIT fail in mode.
func (f *CommitFault) Arm(mode CommitFaultMode) { f.mode.Store(int32(mode)) }

// Fired returns how many COMMITs the fault disrupted.
func (f *CommitFault) Fired() int { return int(f.fired.Load()) }

// Install makes every new connection of cfg pass through the fault.
func (f *CommitFault) Install(cfg *pgxpool.Config) {
	dial := cfg.ConnConfig.DialFunc
	if dial == nil {
		dialer := &net.Dialer{KeepAlive: -1}
		dial = dialer.DialContext
	}
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &faultConn{Conn: c, f: f}, nil
	}
}

// cancelRequestPrefix starts the 16-byte CancelRequest message: its length and
// the request code 80877102.
var cancelRequestPrefix = []byte{0, 0, 0, 16, 0x04, 0xd2, 0x16, 0x2e}

// readyForQueryIdle is the ReadyForQuery message of an idle session.
var readyForQueryIdle = []byte{'Z', 0, 0, 0, 5, 'I'}

type faultConn struct {
	net.Conn
	f *CommitFault

	mu       sync.Mutex
	marked   bool   // the open transaction saw the marker
	tail     []byte // end of the previous read, for markers split across reads
	draining bool   // the COMMIT was sent; discard the reply
	dropped  bool
}

func (c *faultConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	if c.dropped {
		c.mu.Unlock()
		return 0, net.ErrClosed
	}
	if c.f.swallowCancel.Load() && bytes.HasPrefix(p, cancelRequestPrefix) {
		// A cancel request arrives on its own connection; pretend that it was sent.
		c.dropped = true
		c.mu.Unlock()
		_ = c.Conn.Close()
		return len(p), nil
	}
	if sql, ok := simpleQuery(p); ok {
		switch {
		case bytes.EqualFold(sql, []byte("commit")):
			mode := CommitFaultMode(c.f.mode.Load())
			if c.marked && mode != CommitFaultOff && c.f.mode.CompareAndSwap(int32(mode), int32(CommitFaultOff)) {
				c.f.fired.Add(1)
				c.marked = false
				if mode == CommitFaultDropAfterSend {
					c.f.swallowCancel.Store(true)
					c.dropped = true
					c.mu.Unlock()
					n, err := c.Conn.Write(p)
					_ = c.Conn.Close()
					return n, err
				}
				if mode == CommitFaultDropBeforeCommit {
					c.dropped = true
					c.mu.Unlock()
					_ = c.Conn.Close()
					return 0, net.ErrClosed
				}
				c.draining = true
			}
		case bytes.HasPrefix(bytes.ToLower(sql), []byte("begin")), bytes.EqualFold(sql, []byte("rollback")):
			c.marked = false
		}
	}
	c.mu.Unlock()
	return c.Conn.Write(p)
}

func (c *faultConn) Read(p []byte) (int, error) {
	for {
		n, err := c.Conn.Read(p)
		c.mu.Lock()
		if n > 0 {
			data := append(append([]byte(nil), c.tail...), p[:n]...)
			if c.draining {
				if bytes.Contains(data, readyForQueryIdle) {
					c.draining, c.dropped = false, true
					c.mu.Unlock()
					_ = c.Conn.Close()
					return 0, net.ErrClosed
				}
				c.tail = lastBytes(data, len(readyForQueryIdle)-1)
				c.mu.Unlock()
				if err != nil {
					return 0, err
				}
				continue
			}
			if bytes.Contains(data, c.f.marker) {
				c.marked = true
			}
			c.tail = lastBytes(data, len(c.f.marker)-1)
		}
		c.mu.Unlock()
		return n, err
	}
}

func lastBytes(b []byte, n int) []byte {
	if len(b) <= n {
		return append([]byte(nil), b...)
	}
	return append([]byte(nil), b[len(b)-n:]...)
}

// simpleQuery returns the SQL of a write that is exactly one simple Query
// message.
func simpleQuery(p []byte) ([]byte, bool) {
	if len(p) < 6 || p[0] != 'Q' || p[len(p)-1] != 0 {
		return nil, false
	}
	return p[5 : len(p)-1], true
}
