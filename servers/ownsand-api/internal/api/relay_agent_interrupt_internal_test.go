// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
)

// stalledListener accepts connections whose writes stall after limit bytes,
// like a server socket whose peer stopped draining its network path once the
// kernel buffers filled. The test blocks the writes itself instead of filling
// the kernel buffers: how a blocked socket write progresses depends on the
// platform. Linux lets it advance a little at a time, so a write deadline
// often ends a write with partial progress; Windows lets it make none.
type stalledListener struct {
	net.Listener
	limit int
	// blocked counts the writes that stalled.
	blocked atomic.Int64
}

func (l *stalledListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &stalledConn{Conn: c, l: l, left: l.limit, changed: make(chan struct{}), closed: make(chan struct{})}, nil
}

// stalledConn passes its writes until they reach limit bytes and then blocks
// every later write without progress until the write deadline passes or the
// connection closes, as a socket write does when the kernel buffers are full.
// The HTTP/2 write byte timeout ends such a write through the write deadline.
type stalledConn struct {
	net.Conn
	l        *stalledListener
	mu       sync.Mutex
	left     int
	deadline time.Time
	// changed is closed and replaced when the write deadline changes, so
	// that a blocked write reads the new deadline.
	changed chan struct{}
	closed  chan struct{}
	once    sync.Once
}

func (c *stalledConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	pass := c.left > 0
	c.left -= len(p)
	c.mu.Unlock()
	if pass {
		return c.Conn.Write(p)
	}
	c.l.blocked.Add(1)
	for {
		c.mu.Lock()
		deadline, changed := c.deadline, c.changed
		c.mu.Unlock()
		var expired <-chan time.Time
		var timer *time.Timer
		if !deadline.IsZero() {
			wait := time.Until(deadline)
			if wait <= 0 {
				return 0, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(wait)
			expired = timer.C
		}
		select {
		case <-expired:
			return 0, os.ErrDeadlineExceeded
		case <-changed:
			if timer != nil {
				timer.Stop()
			}
		case <-c.closed:
			return 0, net.ErrClosed
		}
	}
}

func (c *stalledConn) setWriteDeadline(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deadline = t
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *stalledConn) SetWriteDeadline(t time.Time) error {
	c.setWriteDeadline(t)
	return c.Conn.SetWriteDeadline(t)
}

func (c *stalledConn) SetDeadline(t time.Time) error {
	c.setWriteDeadline(t)
	return c.Conn.SetDeadline(t)
}

func (c *stalledConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

// dataCountingListener accepts connections that count the HTTP/2 DATA payload
// bytes that the server writes. DATA payload is what consumes the peer's flow
// control window, so the count shows when the server has used the whole
// window that a peer which never reads the stream granted.
type dataCountingListener struct {
	net.Listener
	// data is the DATA payload byte count of every accepted connection.
	data atomic.Int64
}

func (l *dataCountingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &dataCountingConn{Conn: c, l: l}, nil
}

// dataCountingConn parses the HTTP/2 frames that the server writes. A server
// connection writes no connection preface, only frames: a 9-byte header whose
// first 3 bytes are the payload length and whose fourth byte is the type.
// It counts a DATA payload byte only after the underlying connection reports
// that it wrote the byte, so split writes and short writes count each byte
// once.
type dataCountingConn struct {
	net.Conn
	l  *dataCountingListener
	mu sync.Mutex
	// header holds the bytes of a frame header that is not complete yet.
	header []byte
	// remaining is the count of payload bytes of the current frame not yet
	// written.
	remaining int
	// data reports whether the current frame is a DATA frame.
	data bool
}

const (
	http2FrameHeaderLen = 9
	http2FrameTypeData  = 0x0
)

func (c *dataCountingConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.account(p[:n])
	return n, err
}

// account parses written, the bytes that the connection accepted, and adds
// the DATA payload bytes among them to the listener count.
func (c *dataCountingConn) account(written []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(written) > 0 {
		if c.remaining > 0 {
			k := min(c.remaining, len(written))
			if c.data {
				c.l.data.Add(int64(k))
			}
			c.remaining -= k
			written = written[k:]
			continue
		}
		k := min(http2FrameHeaderLen-len(c.header), len(written))
		c.header = append(c.header, written[:k]...)
		written = written[k:]
		if len(c.header) < http2FrameHeaderLen {
			break
		}
		c.remaining = int(c.header[0])<<16 | int(c.header[1])<<8 | int(c.header[2])
		c.data = c.header[3] == http2FrameTypeData
		c.header = c.header[:0]
	}
}

// sendTrace records the transport sends that Run makes, in one total order
// with the moment Run returns. Each event takes the next sequence number, so
// the order holds even when a send ends before the test resumes.
type sendTrace struct {
	seq atomic.Int64
	// active counts the sends that started and did not end.
	active atomic.Int64
	// lastEnd is the sequence number of the latest send end.
	lastEnd atomic.Int64
}

func (tr *sendTrace) wrap(send func(*ownsandv1.DataFrame) error) func(*ownsandv1.DataFrame) error {
	return func(f *ownsandv1.DataFrame) error {
		tr.active.Add(1)
		tr.seq.Add(1)
		defer func() {
			// Take the sequence number before the count drops, so that an
			// observer who sees no active send sees its end stamp too.
			tr.lastEnd.Store(tr.seq.Add(1))
			tr.active.Add(-1)
		}()
		return send(f)
	}
}

type relayInterruptClock struct {
	elapsed atomic.Int64
}

func (*relayInterruptClock) Now() time.Time { return time.Now() }

func (c *relayInterruptClock) Elapsed() time.Duration {
	return time.Duration(c.elapsed.Load())
}

// TestRelayAgentConnectEndsBlockedSendBeforeReturning runs the production
// Connect serving path (RelayAgentWriteInterrupt and serveRelayConn) over a
// real HTTP/2 connection. The agent sends nothing after its first frame, so
// the idle timeout closes the relay connection while the writer's send is
// blocked on the agent. The handler must return only after that send ended:
// returning earlier lets the HTTP/2 server finish the response while the send
// still writes to it (a data race inside net/http).
func TestRelayAgentConnectEndsBlockedSendBeforeReturning(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the stalled and counting listeners and the timing
	// assertions (send blocked for a window, elapsed bound) are sensitive to
	// CPU contention from other tests.
	for _, tc := range []struct {
		name string
		// stallSocket blocks the server's socket writes, as when the
		// client stops draining its network path; otherwise the client
		// reads the socket but never receives the stream, so that the
		// stream's flow control window closes.
		stallSocket bool
	}{
		{name: "flow control window closed", stallSocket: false},
		{name: "socket writes blocked", stallSocket: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limits := relay.Limits{StreamBuffer: datapath.MinWindowSize, MaxStreamsPerConn: 4, MaxStreamsPerGrant: 4,
				Keepalive: 150 * time.Millisecond, IdleTimeout: 600 * time.Millisecond}
			clock := &relayInterruptClock{}
			type result struct {
				err     error
				elapsed time.Duration
				// sendEndedAfterReturn is set when a transport send ended after
				// Run returned, so Run returned while the send was in flight.
				sendEndedAfterReturn bool
				// sendBlocked is set when a relay send was seen blocked, with
				// no send completing for sendBlockedWindow, while the HTTP/2
				// connection had backpressure, before Run returned.
				sendBlocked bool
			}
			// backpressure reports whether the server's HTTP/2 writes can no
			// longer progress: a socket write is blocked, or the stream's flow
			// control window is used up. It is set before the server serves.
			var backpressure func() bool
			handled := make(chan result, 1)
			senderDone := make(chan struct{})
			// sendsStarted and sendsCompleted count the sender's relay sends. A
			// send that started and did not complete is blocked on the agent.
			var sendsStarted, sendsCompleted atomic.Int64
			handler := connect.NewBidiStreamHandler(ownsandv1connect.RelayAgentServiceConnectProcedure,
				func(ctx context.Context, stream *connect.BidiStream[ownsandv1.ConnectRequest, ownsandv1.ConnectResponse]) error {
					start := time.Now()
					conn := relay.NewConnWithClock(ctx, "device", 1, limits, clock)
					s, err := conn.Open(ctx, "grant", "sandbox")
					if err != nil {
						return err
					}
					// Queue frames toward the agent until the writer blocks.
					go func() {
						defer close(senderDone)
						// Random data: Connect compresses a repetitive payload to a few
						// bytes, which would never fill the peer's window.
						data := make([]byte, 512<<10)
						_, _ = rand.Read(data)
						chunk := &ownsandv1.WriteFileRequest{Data: data}
						for {
							sendsStarted.Add(1)
							if err := s.Send(ctx, datapath.MustNewFrame(0, "", chunk)); err != nil {
								return
							}
							sendsCompleted.Add(1)
						}
					}()
					// Watch the sender while Run serves the connection: the send must
					// block before the idle timeout closes the relay connection, which
					// ends the send. Afterwards a blocked send cannot be told from one
					// that never started.
					//
					// A send that makes no progress is not enough: on a busy runner
					// the writer can spend sendBlockedWindow in its first stream.Send
					// (encoding, compression, scheduling) before any HTTP/2 write
					// blocks. The idle close then ends the connection before the
					// fixture blocks a write. So the watch counts only while the
					// fixture shows HTTP/2 backpressure, which lasts until the
					// connection closes.
					const sendBlockedWindow = 100 * time.Millisecond
					runDone := make(chan struct{})
					observed := make(chan bool, 1)
					go func() {
						ticker := time.NewTicker(10 * time.Millisecond)
						defer ticker.Stop()
						var lastCompleted int64 = -1
						var since time.Time
						for {
							select {
							case <-runDone:
								observed <- false
								return
							case <-ticker.C:
							}
							completed := sendsCompleted.Load()
							if !backpressure() || completed == 0 || sendsStarted.Load() <= completed {
								lastCompleted = -1
								continue
							}
							if completed != lastCompleted {
								lastCompleted, since = completed, time.Now()
								continue
							}
							if time.Since(since) >= sendBlockedWindow {
								observed <- true
								// Start the idle close once the fixture has
								// established HTTP/2 backpressure.
								clock.elapsed.Store(int64(limits.IdleTimeout + time.Millisecond))
								return
							}
						}
					}()
					var trace sendTrace
					err = serveRelayConnWith(ctx, conn, time.Now, func() (*ownsandv1.DataFrame, error) {
						req, err := stream.Receive()
						if err != nil {
							return nil, err
						}
						return req.GetFrame(), nil
					}, trace.wrap(func(f *ownsandv1.DataFrame) error {
						return stream.Send(&ownsandv1.ConnectResponse{Frame: f})
					}))
					returnSeq := trace.seq.Add(1)
					activeAtReturn := trace.active.Load()
					close(runDone)
					// A send still in flight at return may end any time later:
					// wait for it, so that its end stamp is compared with the
					// return stamp even when the send ends before this
					// check runs.
					for deadline := time.Now().Add(5 * time.Second); trace.active.Load() > 0 && time.Now().Before(deadline); {
						time.Sleep(time.Millisecond)
					}
					handled <- result{err: err, elapsed: time.Since(start),
						sendEndedAfterReturn: activeAtReturn > 0 || trace.lastEnd.Load() > returnSeq,
						sendBlocked:          <-observed}
					return nil
				})
			var protocols http.Protocols
			protocols.SetUnencryptedHTTP2(true)
			// A write interrupt cannot end a socket write that the kernel
			// buffers block; the HTTP/2 write byte timeout does, and the
			// production server sets it (see newServer in cmd/ownsand-api).
			// Here it is longer than the idle timeout, so that the idle
			// timeout closes the relay connection while the socket write
			// is still blocked. In production that happens when a socket
			// that drains slowly keeps restarting the write byte timeout.
			// A shorter one closes the HTTP/2 connection first, and Run
			// then ends with the canceled request context instead.
			srv := &http.Server{Handler: RelayAgentWriteInterrupt(handler), Protocols: &protocols,
				HTTP2: &http.HTTP2Config{WriteByteTimeout: 2 * time.Second}}
			tcpListener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			// streamWindow is the flow control window that the client grants
			// for the stream. The client never reads the stream, so it never
			// grants more.
			const streamWindow = 1 << 20
			var listener net.Listener
			var stalled *stalledListener
			if tc.stallSocket {
				stalled = &stalledListener{Listener: tcpListener, limit: 64 << 10}
				listener = stalled
				backpressure = func() bool { return stalled.blocked.Load() > 0 }
			} else {
				counted := &dataCountingListener{Listener: tcpListener}
				listener = counted
				backpressure = func() bool { return counted.data.Load() >= streamWindow }
			}
			go func() { _ = srv.Serve(listener) }()
			t.Cleanup(func() { _ = srv.Close() })

			var clientProtocols http.Protocols
			clientProtocols.SetUnencryptedHTTP2(true)
			transport := &http.Transport{Protocols: &clientProtocols,
				HTTP2: &http.HTTP2Config{MaxReceiveBufferPerStream: streamWindow}}
			t.Cleanup(transport.CloseIdleConnections)
			client := ownsandv1connect.NewRelayAgentServiceClient(&http.Client{Transport: transport}, "http://"+listener.Addr().String())
			cs := client.Connect(context.Background())
			// The first request frame grants the credit for stream 1, so that the
			// server's writer has frames to send. The client sends nothing after it.
			grant := datapath.MustNewFrame(1, "sandbox", &ownsandv1.RelayWindowUpdate{IncrementBytes: datapath.MaxWindowSize})
			if err := cs.Send(&ownsandv1.ConnectRequest{Frame: grant}); err != nil {
				t.Fatal(err)
			}

			select {
			case r := <-handled:
				if !errors.Is(r.err, relay.ErrIdle) {
					t.Fatalf("Run = %v, want %v", r.err, relay.ErrIdle)
				}
				if r.sendEndedAfterReturn {
					t.Fatal("the handler returned while a stream.Send was still in flight")
				}
				if r.elapsed > 10*time.Second {
					t.Fatalf("the connection closed after %v", r.elapsed)
				}
				if !r.sendBlocked {
					t.Fatal("no relay send blocked before the idle timeout closed the connection")
				}
				if stalled != nil && stalled.blocked.Load() == 0 {
					t.Fatal("no server socket write blocked")
				}
			case <-time.After(15 * time.Second):
				t.Fatal("the handler did not return for an idle connection with a blocked send")
			}
			select {
			case <-senderDone:
			case <-time.After(5 * time.Second):
				t.Fatal("the stream sender is still running after the connection closed")
			}
		})
	}
}

// shortWriteConn is a net.Conn stub whose Write accepts at most the next
// scripted number of bytes and returns the scripted error with it.
type shortWriteConn struct {
	net.Conn
	accept []int
	err    error
}

func (c *shortWriteConn) Write(p []byte) (int, error) {
	n := len(p)
	if len(c.accept) > 0 {
		n = min(n, c.accept[0])
		c.accept = c.accept[1:]
		if n < len(p) {
			return n, c.err
		}
	}
	return n, nil
}

func http2TestFrame(frameType byte, payload int) []byte {
	frame := make([]byte, http2FrameHeaderLen+payload)
	frame[0], frame[1], frame[2] = byte(payload>>16), byte(payload>>8), byte(payload)
	frame[3] = frameType
	return frame
}

func TestDataCountingConnCountsOnlyWrittenDataPayload(t *testing.T) {
	t.Parallel()

	errShort := errors.New("short write")
	data := http2TestFrame(http2FrameTypeData, 100)
	headers := http2TestFrame(0x1, 40)

	tests := []struct {
		name string
		// writes are the buffers that the server writes, in order.
		writes [][]byte
		// accept is how many bytes each write is allowed to accept.
		accept []int
		want   int64
	}{
		{name: "header only write adds nothing", writes: [][]byte{data[:http2FrameHeaderLen]}, want: 0},
		{name: "whole frame", writes: [][]byte{data}, want: 100},
		{
			name:   "header split across writes",
			writes: [][]byte{data[:4], data[4:http2FrameHeaderLen], data[http2FrameHeaderLen:]},
			want:   100,
		},
		{
			name:   "payload split across writes counts each byte once",
			writes: [][]byte{data[:http2FrameHeaderLen+10], data[http2FrameHeaderLen+10 : http2FrameHeaderLen+60], data[http2FrameHeaderLen+60:]},
			want:   100,
		},
		{
			name:   "partial payload counts only the written bytes",
			writes: [][]byte{data[:http2FrameHeaderLen+30]},
			want:   30,
		},
		{name: "non data frame adds nothing", writes: [][]byte{headers}, want: 0},
		{name: "data after non data frame", writes: [][]byte{append(append([]byte{}, headers...), data...)}, want: 100},
		{
			name:   "short write with an error counts only the bytes written",
			writes: [][]byte{data},
			accept: []int{http2FrameHeaderLen + 25},
			want:   25,
		},
		{
			name:   "short write inside the header counts nothing",
			writes: [][]byte{data},
			accept: []int{5},
			want:   0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l := &dataCountingListener{}
			c := &dataCountingConn{Conn: &shortWriteConn{accept: tc.accept, err: errShort}, l: l}
			for _, w := range tc.writes {
				n, err := c.Write(w)
				if err != nil && !errors.Is(err, errShort) {
					t.Fatalf("Write() error = %v", err)
				}
				if err == nil && n != len(w) {
					t.Fatalf("Write() = %d, nil, want %d", n, len(w))
				}
			}
			if got := l.data.Load(); got != tc.want {
				t.Fatalf("counted DATA payload = %d, want %d", got, tc.want)
			}
		})
	}
}
