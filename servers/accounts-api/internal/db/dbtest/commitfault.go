// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtest

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5/pgconn"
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
	// discards the cancel request that pgx sends when it closes the dropped
	// connection, as a client whose network failed could not deliver it. The
	// cancel requests of other connections reach PostgreSQL.
	CommitFaultDropAfterSend
	// CommitFaultHoldReply lets PostgreSQL run the COMMIT and then holds the
	// reply back from the client until Release runs. The transaction is
	// durable and its locks are free while the client still waits for the
	// reply, so a test can run another transaction in that window. Held
	// reports when the reply is held. The fault holds one COMMIT: Release
	// ends the hold for good, and a connection that closes ends it too.
	CommitFaultHoldReply
)

// CommitFaultFollowUp selects a second disruption, which follows the COMMIT
// that CommitFault disrupted in the mode of Arm, so a test can also fail the
// next transaction, for example the lookup that recovers an unknown commit
// outcome. That transaction needs no marker.
type CommitFaultFollowUp int32

const (
	// CommitFaultNoFollowUp injects nothing more.
	CommitFaultNoFollowUp CommitFaultFollowUp = iota
	// CommitFaultFollowUpDropBegin drops the connection before the next BEGIN
	// reaches PostgreSQL, so that transaction fails before its first
	// statement.
	CommitFaultFollowUpDropBegin
	// CommitFaultFollowUpDropCommit drops the connection before the next COMMIT
	// reaches PostgreSQL, so the statements of that transaction succeed and
	// only its end fails.
	CommitFaultFollowUpDropCommit
)

// CommitFault injects a lost COMMIT reply into pooled connections. It selects
// the transaction by a marker: the server sends a NOTICE that contains the
// marker text (for example from a trigger that runs RAISE NOTICE) while the
// transaction is open. The fault fires once, on the first marked COMMIT after
// Arm, and then disarms. Only test fixtures use it.
type CommitFault struct {
	marker   []byte
	mode     atomic.Int32
	followUp atomic.Int32
	fired    atomic.Int32
	// discarded holds, as string keys, the CancelRequest messages of the
	// connections that CommitFaultDropAfterSend dropped; see unixCancelConn.
	discarded sync.Map
	// held receives one value when CommitFaultHoldReply holds a reply.
	held chan struct{}
	// release ends the hold of CommitFaultHoldReply once it is closed.
	release     chan struct{}
	releaseOnce sync.Once
}

// NewCommitFault returns a disarmed fault for transactions whose server
// messages contain marker.
func NewCommitFault(marker string) *CommitFault {
	return &CommitFault{marker: []byte(marker), held: make(chan struct{}, 1), release: make(chan struct{})}
}

// Held returns a channel that receives a value once CommitFaultHoldReply
// holds the reply of a COMMIT that PostgreSQL has already run.
func (f *CommitFault) Held() <-chan struct{} { return f.held }

// Release lets the held COMMIT reply through. It is safe to call more than
// once, and before the fault holds a reply: the reply is then not held.
func (f *CommitFault) Release() { f.releaseOnce.Do(func() { close(f.release) }) }

// Arm makes the next marked COMMIT fail in mode.
func (f *CommitFault) Arm(mode CommitFaultMode) { f.mode.Store(int32(mode)) }

// ArmFollowUp makes the fault disrupt one more statement after the COMMIT of
// Arm: the first BEGIN or COMMIT, as followUp selects, that any connection of
// the fault sends after that COMMIT.
func (f *CommitFault) ArmFollowUp(followUp CommitFaultFollowUp) { f.followUp.Store(int32(followUp)) }

// Fired returns how many statements the fault disrupted: the COMMIT of Arm and
// the statement of ArmFollowUp.
func (f *CommitFault) Fired() int { return int(f.fired.Load()) }

// takeFollowUp reports whether sql is the statement that the armed follow-up
// disrupts, and then disarms the follow-up.
func (f *CommitFault) takeFollowUp(sql []byte) bool {
	followUp := CommitFaultFollowUp(f.followUp.Load())
	var matches bool
	switch followUp {
	case CommitFaultFollowUpDropBegin:
		matches = bytes.HasPrefix(bytes.ToLower(sql), []byte("begin"))
	case CommitFaultFollowUpDropCommit:
		matches = bytes.EqualFold(sql, []byte("commit"))
	}
	if !matches || f.fired.Load() == 0 || !f.followUp.CompareAndSwap(int32(followUp), int32(CommitFaultNoFollowUp)) {
		return false
	}
	f.fired.Add(1)
	return true
}

// Install makes every new connection of cfg pass through the fault. It works
// with plaintext and TLS connections: the fault wraps the connection in
// pgconn.Config.AfterNetConnect, which pgx calls after the TLS handshake, so
// the fault sees the PostgreSQL protocol and not TLS records. Install keeps the
// TLS settings of cfg and runs an AfterNetConnect hook that cfg already has
// before the fault wraps the connection.
func (f *CommitFault) Install(cfg *pgxpool.Config) {
	prevAfter := cfg.ConnConfig.AfterNetConnect
	cfg.ConnConfig.AfterNetConnect = func(ctx context.Context, pc *pgconn.Config, conn net.Conn) (net.Conn, error) {
		if prevAfter != nil {
			var err error
			if conn, err = prevAfter(ctx, pc, conn); err != nil {
				return nil, err
			}
		}
		return newFaultConn(conn, f), nil
	}

	// A CancelRequest message names a backend by its PID and secret key, which
	// pgx learns during the startup, so read them after it.
	prevConnected := cfg.ConnConfig.AfterConnect
	cfg.ConnConfig.AfterConnect = func(ctx context.Context, pc *pgconn.PgConn) error {
		if c, ok := pc.Conn().(*faultConn); ok {
			c.identify(pc.PID(), pc.SecretKey())
		}
		if prevConnected != nil {
			return prevConnected(ctx, pc)
		}
		return nil
	}

	// pgx opens the connection of a cancel request with DialFunc and never calls
	// AfterNetConnect for it, so DialFunc is the place to discard cancel
	// requests; see CommitFaultDropAfterSend.
	dial := cfg.ConnConfig.DialFunc
	if dial == nil {
		dialer := &net.Dialer{KeepAlive: -1}
		dial = dialer.DialContext
	}
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network == discardedCancelNetwork {
			return nil, errCancelDiscarded
		}
		c, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		if network == "unix" {
			// A Unix socket is never TLS and pgx dials the cancel connection with
			// the same network as the main connection (see faultConn.RemoteAddr),
			// so recognize the cancel request itself.
			return &unixCancelConn{Conn: c, f: f}, nil
		}
		return c, nil
	}
}

// errCancelDiscarded is the dial error of a discarded cancel request. pgx
// ignores the error of a cancel request that it sent while it closed a failed
// connection.
var errCancelDiscarded = errors.New("dbtest: cancel request discarded by the commit fault")

// discardedCancelNetwork is the network of a cancel request that the fault
// discards. pgx dials a cancel request to the network and address that
// RemoteAddr of the failed connection returns. TLS hides the cancel request
// message from the connection that DialFunc returns, so faultConn.RemoteAddr
// of a dropped connection returns this network (except for Unix sockets), and
// the DialFunc of Install refuses it.
const discardedCancelNetwork = "commit-fault-discarded-cancel"

// discardedCancelAddr is the remote address of a dropped faultConn.
type discardedCancelAddr struct{ net.Addr }

func (discardedCancelAddr) Network() string { return discardedCancelNetwork }

// cancelRequest returns the CancelRequest message that pgx sends for the
// backend with pid and secretKey: the message length, the request code
// 80877102, the PID and the key, whose length depends on the protocol version.
func cancelRequest(pid uint32, secretKey []byte) []byte {
	msg := binary.BigEndian.AppendUint32(nil, uint32(12+len(secretKey)))
	msg = binary.BigEndian.AppendUint32(msg, 80877102)
	msg = binary.BigEndian.AppendUint32(msg, pid)
	return append(msg, secretKey...)
}

// unixCancelConn discards the cancel request of a dropped connection that
// arrives on a Unix socket, where the message is plaintext and pgx dials with
// the same network as for the main connection.
type unixCancelConn struct {
	net.Conn
	f *CommitFault
}

func (c *unixCancelConn) Write(p []byte) (int, error) {
	if _, ok := c.f.discarded.Load(string(p)); ok {
		// A cancel request arrives on its own connection; pretend that it was sent.
		_ = c.Conn.Close()
		return len(p), nil
	}
	return c.Conn.Write(p)
}

// readyForQueryIdle is the ReadyForQuery message of an idle session.
var readyForQueryIdle = []byte{'Z', 0, 0, 0, 5, 'I'}

type faultConn struct {
	net.Conn
	f *CommitFault

	// cancelDiscarded is set when CommitFaultDropAfterSend drops the
	// connection; RemoteAddr reads it from the goroutine that cancels.
	cancelDiscarded atomic.Bool

	mu       sync.Mutex
	marked   bool   // the open transaction saw the marker
	tail     []byte // end of the previous read, for markers split across reads
	draining bool   // the COMMIT was sent; discard the reply
	holding  bool   // the COMMIT was sent; hold the reply until Release
	dropped  bool

	cancelRequest []byte // the CancelRequest message of this connection

	closeOnce sync.Once
	closed    chan struct{} // closed by Close; created by newFaultConn
}

func newFaultConn(conn net.Conn, f *CommitFault) *faultConn {
	return &faultConn{Conn: conn, f: f, closed: make(chan struct{})}
}

// Close closes the connection and ends a hold on its reply.
func (c *faultConn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

// identify records the cancel request that pgx sends for this connection.
func (c *faultConn) identify(pid uint32, secretKey []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cancelRequest = cancelRequest(pid, secretKey)
}

// discardCancel makes the fault discard the cancel request of this connection.
// The caller holds mu.
func (c *faultConn) discardCancel() {
	c.cancelDiscarded.Store(true)
	if len(c.cancelRequest) > 0 {
		c.f.discarded.Store(string(c.cancelRequest), struct{}{})
	}
}

// RemoteAddr marks the address of a connection whose cancel request the fault
// discards; see discardedCancelNetwork.
func (c *faultConn) RemoteAddr() net.Addr {
	addr := c.Conn.RemoteAddr()
	if addr == nil || addr.Network() == "unix" || !c.cancelDiscarded.Load() {
		return addr
	}
	return discardedCancelAddr{addr}
}

func (c *faultConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	if c.dropped {
		c.mu.Unlock()
		return 0, net.ErrClosed
	}
	if sql, ok := simpleQuery(p); ok {
		if c.f.takeFollowUp(sql) {
			c.dropped = true
			c.mu.Unlock()
			_ = c.Conn.Close()
			return 0, net.ErrClosed
		}
		switch {
		case bytes.EqualFold(sql, []byte("commit")):
			mode := CommitFaultMode(c.f.mode.Load())
			if c.marked && mode != CommitFaultOff && c.f.mode.CompareAndSwap(int32(mode), int32(CommitFaultOff)) {
				c.f.fired.Add(1)
				c.marked = false
				if mode == CommitFaultDropAfterSend {
					// Before the close: pgx sends its cancel request as soon
					// as it sees the failure.
					c.discardCancel()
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
				if mode == CommitFaultHoldReply {
					c.holding = true
				} else {
					c.draining = true
				}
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
			if c.holding {
				if bytes.Contains(data, readyForQueryIdle) {
					c.holding = false
					c.mu.Unlock()
					select {
					case c.f.held <- struct{}{}:
					default:
					}
					select {
					case <-c.f.release:
					case <-c.closed:
					}
					return n, err
				}
				// The reply is incomplete (the CommandComplete arrived first):
				// pass it on. The client returns only at ReadyForQuery, which is
				// the message that the next read holds.
				c.tail = lastBytes(data, len(readyForQueryIdle)-1)
				c.mu.Unlock()
				return n, err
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
