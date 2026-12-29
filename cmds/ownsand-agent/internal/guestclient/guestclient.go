// SPDX-License-Identifier: FSL-1.1-ALv2

// Package guestclient connects the agent to the guest helper of one
// sandbox: Connect GuestService over HTTP/2 without TLS on the hypervisor
// socket that the runtime dials.
package guestclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// Dialer connects to the guest helper.
type Dialer func(ctx context.Context) (net.Conn, error)

// DialError reports that a dial to the guest helper failed, so the failed
// call sent no request byte to the helper. Callers that must never deliver a
// request twice use it as the proof that a request was not delivered: any
// other error of a call can follow a delivered request.
type DialError struct {
	Err error
}

func (e *DialError) Error() string { return "dial guest helper: " + e.Err.Error() }

// Unwrap returns the error of the dialer.
func (e *DialError) Unwrap() error { return e.Err }

// Client is the GuestService client of one sandbox.
type Client struct {
	dial      Dialer
	transport *http.Transport
	svc       ownsandv1connect.GuestServiceClient

	mu sync.Mutex
	// conns are the open connections, and disconnected is set by Disconnect.
	conns        map[*clientConn]struct{}
	disconnected bool
}

// clientConn leaves the connection list of its client when it closes.
type clientConn struct {
	net.Conn
	client *Client
}

func (c *clientConn) Close() error {
	c.client.mu.Lock()
	delete(c.client.conns, c)
	c.client.mu.Unlock()
	return c.Conn.Close()
}

// errDisconnected is the dial error of a client after Disconnect.
var errDisconnected = errors.New("guestclient: the VM of the client is gone")

// track registers conn, or closes it when the client is disconnected.
func (c *Client) track(conn net.Conn) (net.Conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.disconnected {
		_ = conn.Close()
		return nil, errDisconnected
	}
	tracked := &clientConn{Conn: conn, client: c}
	c.conns[tracked] = struct{}{}
	return tracked, nil
}

// Disconnect closes every connection of the client, also those with an open
// call, and fails every later dial. The manager calls it when a pause stopped
// the VM: a call must not wait for an answer of a guest that is gone, and the
// restored VM gets a new client.
func (c *Client) Disconnect() {
	c.mu.Lock()
	c.disconnected = true
	conns := c.conns
	c.conns = map[*clientConn]struct{}{}
	c.mu.Unlock()
	for conn := range conns {
		_ = conn.Conn.Close()
	}
	c.transport.CloseIdleConnections()
}

const maxResponseBytes = datapath.MaxFrameSize + (64 << 10)

// IsResponseTooLarge reports whether Connect rejected a response at the
// client's receive limit.
func IsResponseTooLarge(err error) bool {
	var rpcErr *connect.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code() != connect.CodeResourceExhausted || connect.IsWireError(rpcErr) {
		return false
	}
	// Connect v1.21.1 uses the same code for other errors, including HTTP/2
	// bandwidth limits. Match its receive and decompression limit messages
	// until Connect exposes a distinct size-limit error.
	limit := strconv.Itoa(maxResponseBytes)
	message := rpcErr.Message()
	return (strings.HasPrefix(message, "message size ") && strings.HasSuffix(message, " is larger than configured max "+limit)) ||
		strings.HasPrefix(message, "message is larger than configured max "+limit+" - unable to determine message size:")
}

// New returns a client that dials with dial. A failure of dial reaches the
// caller of a call as a *DialError, reachable with errors.As.
func New(dial Dialer) *Client {
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	c := &Client{dial: dial, conns: map[*clientConn]struct{}{}}
	transport := &http.Transport{
		Protocols: &protocols,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			conn, err := dial(ctx)
			if err == nil {
				conn, err = c.track(conn)
			}
			if err != nil {
				return nil, &DialError{Err: err}
			}
			return conn, nil
		},
		IdleConnTimeout: 5 * time.Minute,
	}
	hc := &http.Client{Transport: transport}
	c.transport = transport
	c.svc = ownsandv1connect.NewGuestServiceClient(hc, "http://ownsand-guest",
		connect.WithReadMaxBytes(maxResponseBytes),
		connect.WithAcceptCompression("gzip", nil, nil),
	)
	return c
}

// WithDialer returns a new client, without shared connections, that dials
// with wrap applied to the dialer of c. Fault-injection tests use it to make
// a dial fail or to cut an established connection.
func (c *Client) WithDialer(wrap func(Dialer) Dialer) *Client {
	return New(wrap(c.dial))
}

// CheckReady asks the guest helper once.
func (c *Client) CheckReady(ctx context.Context) (*ownsandv1.CheckReadyResponse, error) {
	resp, err := c.svc.CheckReady(ctx, connect.NewRequest(&ownsandv1.CheckReadyRequest{}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// readyAttemptTimeout bounds one CheckReady attempt of WaitReady.
const readyAttemptTimeout = 2 * time.Second

// WaitReady polls CheckReady until it succeeds or ctx ends.
func (c *Client) WaitReady(ctx context.Context, interval time.Duration) (*ownsandv1.CheckReadyResponse, error) {
	var lastErr error
	for {
		attempt, cancel := context.WithTimeout(ctx, readyAttemptTimeout)
		resp, err := c.CheckReady(attempt)
		// Judge the attempt before cancel releases its context. A reply that
		// completes at or after the attempt deadline is an expired attempt.
		attemptExpired := attempt.Err() != nil
		if deadline, ok := attempt.Deadline(); ok && !time.Now().Before(deadline) {
			// The deadline can pass before the context timer signals it.
			attemptExpired = true
		}
		cancel()
		if err == nil {
			// Keep the error of an earlier failed probe with the context error.
			if err := ctx.Err(); err != nil {
				return nil, withLastProbeError(err, lastErr)
			}
			// The deadline can pass before the context timer signals it.
			if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
				return nil, withLastProbeError(context.DeadlineExceeded, lastErr)
			}
			if !attemptExpired {
				return resp, nil
			}
			// Only the attempt budget ended; retry within the caller budget.
			err = fmt.Errorf("check guest readiness: attempt exceeded %v: %w", readyAttemptTimeout, context.DeadlineExceeded)
		}
		// An attempt that the caller ended did not complete, so it has no
		// diagnostic to replace the one of the last completed probe.
		if lastErr == nil || !endedByCaller(ctx, err) {
			lastErr = err
		}
		c.transport.CloseIdleConnections()
		select {
		case <-ctx.Done():
			return nil, errors.Join(ctx.Err(), lastErr)
		case <-time.After(interval):
		}
		// When the caller context ends together with the retry timer, select
		// picks either case at random. Report the failed attempt instead of
		// probing again, so the probe error is not replaced by a context error.
		if err := ctx.Err(); err != nil {
			return nil, errors.Join(err, lastErr)
		}
		// The deadline can pass before the context timer signals it.
		if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
			return nil, errors.Join(context.DeadlineExceeded, lastErr)
		}
	}
}

// endedByCaller reports that err is the end of the caller context, not a
// failure of the probe itself. The transport can report the context error or
// the cancellation cause.
func endedByCaller(ctx context.Context, err error) bool {
	ctxErr := ctx.Err()
	return ctxErr != nil && (errors.Is(err, ctxErr) || errors.Is(err, context.Cause(ctx)))
}

// withLastProbeError joins the caller context error with the error of the last
// failed probe. Without an earlier failure it returns ctxErr itself, so callers
// that compare it with the context sentinel keep working.
func withLastProbeError(ctxErr, lastErr error) error {
	if lastErr == nil {
		return ctxErr
	}
	return errors.Join(ctxErr, lastErr)
}

// SetClock sets the guest clock to t.
func (c *Client) SetClock(ctx context.Context, t time.Time) error {
	_, err := c.svc.SetClock(ctx, connect.NewRequest(&ownsandv1.SetClockRequest{Now: timestamppb.New(t)}))
	return err
}

// SetClockOnce sets the guest clock on a dedicated client and closes its
// connections when the call returns.
func SetClockOnce(ctx context.Context, dial Dialer, t time.Time) error {
	var mu sync.Mutex
	var conns []net.Conn
	var finished bool
	defer func() {
		mu.Lock()
		finished = true
		mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	}()
	client := New(func(ctx context.Context) (net.Conn, error) {
		conn, err := dial(ctx)
		if err != nil {
			return nil, err
		}
		mu.Lock()
		if !finished {
			conns = append(conns, conn)
			mu.Unlock()
			return conn, nil
		}
		mu.Unlock()
		// The HTTP transport can finish a dial after the RPC returns.
		_ = conn.Close()
		return nil, net.ErrClosed
	})
	return client.SetClock(ctx, t)
}

// Serve opens one Serve stream. The agent opens one stream per operation.
// The stream ends when ctx ends.
func (c *Client) Serve(ctx context.Context) *connect.BidiStreamForClient[ownsandv1.ServeRequest, ownsandv1.ServeResponse] {
	s := c.svc.Serve(ctx)
	CloseOnDone(ctx, s)
	return s
}

// requestCloser is the request side of a client stream.
type requestCloser interface {
	CloseRequest() error
}

// CloseOnDone closes the request side of a bidirectional client stream
// when ctx ends.
//
// Workaround: the HTTP/2 client transport of net/http watches the request
// context only after the request body ends, so a canceled context does not
// unblock Receive while the request body of a bidirectional stream is still
// open. Closing the request body lets the transport observe the canceled
// context and abort the stream. Remove this when net/http aborts an HTTP/2
// stream on context cancellation while the request body is open.
func CloseOnDone(ctx context.Context, s requestCloser) {
	context.AfterFunc(ctx, func() { _ = s.CloseRequest() })
}

// Close closes idle connections.
func (c *Client) Close() {
	c.transport.CloseIdleConnections()
}
