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
	// durable but the client sees a connection error. The fault drops only a
	// reply that confirms the commit: a CommandComplete with the tag COMMIT, no
	// ErrorResponse and a final ReadyForQuery for an idle session. When
	// PostgreSQL rejects the COMMIT (for example with SQLSTATE 23505 from a
	// deferred unique constraint, or with the tag ROLLBACK), the fault passes
	// the original reply to the client, leaves the connection open and does not
	// count the COMMIT in Fired. A rejected COMMIT still consumes the arm.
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
	// discarded holds, as string keys, the CancelRequest messages of the
	// connections that CommitFaultDropAfterSend dropped; see unixCancelConn.
	discarded sync.Map
}

// NewCommitFault returns a disarmed fault for transactions whose server
// messages contain marker.
func NewCommitFault(marker string) *CommitFault { return &CommitFault{marker: []byte(marker)} }

// Arm makes the next marked COMMIT fail in mode.
func (f *CommitFault) Arm(mode CommitFaultMode) { f.mode.Store(int32(mode)) }

// Fired returns how many COMMITs the fault disrupted. CommitFaultDropBeforeCommit
// and CommitFaultDropAfterSend count the COMMIT when they drop it. CommitFaultLoseReply
// counts it when it drops the reply that confirms the commit, and does not
// count a COMMIT that PostgreSQL rejected.
func (f *CommitFault) Fired() int { return int(f.fired.Load()) }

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
		return &faultConn{Conn: conn, f: f}, nil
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

// Message types of the PostgreSQL backend messages that the fault inspects.
const (
	msgCommandComplete = 'C'
	msgErrorResponse   = 'E'
	msgReadyForQuery   = 'Z'

	// txStatusIdle is the ReadyForQuery status of a session outside a
	// transaction block.
	txStatusIdle = 'I'
	// commitTag is the CommandComplete tag of a COMMIT that committed. A COMMIT
	// of an aborted transaction completes with the tag ROLLBACK instead.
	commitTag = "COMMIT"
)

// commitReply parses the backend reply to one simple-query COMMIT. The reply
// reaches the connection in reads of any size, so feed collects the bytes and
// parses a message only when all of its bytes have arrived. The reply ends at
// the first ReadyForQuery message.
type commitReply struct {
	raw    []byte // every byte of the reply so far, for a pass-through
	parsed int    // the end of the last complete message in raw

	tags      []string // CommandComplete tags
	failed    bool     // the reply holds an ErrorResponse
	malformed bool     // a message length is invalid
	done      bool     // the ReadyForQuery message arrived
	status    byte     // the transaction status of that ReadyForQuery message
}

// feed adds bytes of the reply and reports whether the reply is complete: it
// ended with a ReadyForQuery message, or its framing is invalid and the fault
// cannot tell the outcome.
func (r *commitReply) feed(b []byte) bool {
	r.raw = append(r.raw, b...)
	for !r.done && !r.malformed && len(r.raw)-r.parsed >= 5 {
		msg := r.raw[r.parsed:]
		length := int(binary.BigEndian.Uint32(msg[1:5])) // includes these four bytes
		if length < 4 {
			r.malformed = true
			break
		}
		if len(msg)-1 < length {
			break // the message continues in a later read
		}
		body := msg[5 : 1+length]
		switch msg[0] {
		case msgCommandComplete:
			tag, _, _ := bytes.Cut(body, []byte{0})
			r.tags = append(r.tags, string(tag))
		case msgErrorResponse:
			r.failed = true
		case msgReadyForQuery:
			if len(body) != 1 {
				r.malformed = true
				break
			}
			r.done, r.status = true, body[0]
		}
		if !r.malformed {
			r.parsed += 1 + length
		}
	}
	return r.done || r.malformed
}

// committed reports whether a complete reply confirms the commit: exactly one
// CommandComplete with the tag COMMIT, no ErrorResponse and an idle session at
// the end. Every other complete reply (an ErrorResponse, the tag ROLLBACK, a
// status other than idle, or an invalid frame) is a rejection or an outcome
// that the fault cannot confirm, and the client must see it unchanged.
func (r *commitReply) committed() bool {
	return r.done && !r.malformed && !r.failed && r.status == txStatusIdle &&
		len(r.tags) == 1 && r.tags[0] == commitTag
}

type faultConn struct {
	net.Conn
	f *CommitFault

	// cancelDiscarded is set when CommitFaultDropAfterSend drops the
	// connection; RemoteAddr reads it from the goroutine that cancels.
	cancelDiscarded atomic.Bool

	mu sync.Mutex
	// The fields below are guarded by mu. The states of a connection are:
	//
	//   idle      draining is nil and marked is false. Read looks for the marker
	//             and sets marked when it sees it. BEGIN and ROLLBACK clear it.
	//   marked    A COMMIT arrives and the arm is claimed with one
	//             compare-and-swap in Write, which consumes the arm whatever
	//             the outcome. By mode:
	//             - DropBeforeCommit closes the connection and counts Fired.
	//             - DropAfterSend sends the COMMIT, closes the connection and
	//               counts Fired.
	//             - LoseReply sends the COMMIT and enters draining.
	//   draining  Read holds back the reply and feeds it to commitReply until
	//             the reply is complete:
	//             - the reply confirms the commit: Read drops the reply, closes
	//               the connection (dropped), counts Fired once and returns a
	//               connection error.
	//             - the reply is a rejection: Read releases the held bytes to
	//               the client in order, leaves draining and does not count
	//               Fired. The connection stays open.
	//             - a read fails before the reply is complete: Read returns the
	//               error and keeps the held bytes.
	marked   bool   // the open transaction saw the marker
	tail     []byte // end of the previous read, for markers split across reads
	draining *commitReply
	released []byte // reply bytes that Read returns to the client before it reads more
	dropped  bool

	cancelRequest []byte // the CancelRequest message of this connection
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
		switch {
		case bytes.EqualFold(sql, []byte("commit")):
			mode := CommitFaultMode(c.f.mode.Load())
			if c.marked && mode != CommitFaultOff && c.f.mode.CompareAndSwap(int32(mode), int32(CommitFaultOff)) {
				c.marked = false
				switch mode {
				case CommitFaultDropAfterSend:
					c.f.fired.Add(1)
					// Before the close: pgx sends its cancel request as soon
					// as it sees the failure.
					c.discardCancel()
					c.dropped = true
					c.mu.Unlock()
					n, err := c.Conn.Write(p)
					_ = c.Conn.Close()
					return n, err
				case CommitFaultDropBeforeCommit:
					c.f.fired.Add(1)
					c.dropped = true
					c.mu.Unlock()
					_ = c.Conn.Close()
					return 0, net.ErrClosed
				case CommitFaultLoseReply:
					// Fired counts the COMMIT when Read confirms that it committed.
					c.draining = &commitReply{}
					c.tail = nil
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
		c.mu.Lock()
		if len(c.released) > 0 {
			n := copy(p, c.released)
			c.released = c.released[n:]
			c.mu.Unlock()
			return n, nil
		}
		c.mu.Unlock()

		n, err := c.Conn.Read(p)
		c.mu.Lock()
		if n > 0 {
			if c.draining != nil {
				if !c.draining.feed(p[:n]) {
					c.mu.Unlock()
					if err != nil {
						return 0, err
					}
					continue
				}
				reply := c.draining
				c.draining = nil
				if reply.committed() {
					c.f.fired.Add(1)
					c.dropped = true
					c.mu.Unlock()
					_ = c.Conn.Close()
					return 0, net.ErrClosed
				}
				// PostgreSQL rejected the COMMIT, or the reply is not one that
				// the fault can confirm: hand the original bytes to the client.
				c.released = reply.raw
				c.mu.Unlock()
				continue
			}
			data := append(append([]byte(nil), c.tail...), p[:n]...)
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
