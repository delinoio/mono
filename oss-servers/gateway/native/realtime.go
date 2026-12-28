// SPDX-License-Identifier: Apache-2.0

package native

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// Complete the upstream handshake before upgrading the client. Once either
// direction has exchanged frames, no failure can restart the session.
func realtime(ctx context.Context, w http.ResponseWriter, r *http.Request, q Request, t Target) Result {
	if t.Mock != nil {
		return failure(400, "unsupported_mock_realtime", false)
	}
	req, err := upstream(ctx, q, r, t)
	if err != nil {
		return failure(400, "invalid_target", false)
	}
	dial := ctx
	if t.First > 0 {
		var cancel context.CancelFunc
		dial, cancel = context.WithTimeout(ctx, t.First)
		defer cancel()
	}
	// The transport can write the handshake on a reused connection and then dial
	// again, so a later dial error alone does not show that nothing was sent.
	var sent atomic.Bool
	trace := &httptrace.ClientTrace{WroteHeaders: func() { sent.Store(true) }}
	peer, resp, err := websocket.Dial(httptrace.WithClientTrace(dial, trace), req.URL.String(), &websocket.DialOptions{
		HTTPClient: t.client(), HTTPHeader: req.Header, Subprotocols: []string{"realtime"},
	})
	if err != nil {
		if resp != nil {
			if resp.Body != nil {
				defer resp.Body.Close()
			}
			if resp.StatusCode >= 400 {
				return refuse(resp)
			}
		}
		if dial.Err() == nil && !sent.Load() && neverConnected(err) {
			return failure(http.StatusBadGateway, "upstream_failure", true)
		}
		return Result{Status: 502, Code: "uncertain", Uncertain: true}
	}
	defer peer.CloseNow()
	client, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"realtime"}})
	if err != nil {
		return Result{Status: http.StatusBadRequest, Code: "invalid_upgrade", Committed: true, ClientRejected: true}
	}
	defer client.CloseNow()
	peer.SetReadLimit(16 << 20)
	client.SetReadLimit(16 << 20)
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// Every deadline ends the session through ctx, so that it has one outcome
	// whichever direction was waiting.
	expire := func() { cancel(context.DeadlineExceeded) }
	// The idle timeout measures the whole session: a frame in either direction
	// restarts it. No limit applies before the first frame.
	active := func() {}
	if t.Idle > 0 {
		idle := time.AfterFunc(math.MaxInt64, expire)
		defer idle.Stop()
		active = func() { idle.Reset(t.Idle) }
	}
	provider := active
	if t.First > 0 {
		first := time.AfterFunc(t.First, expire)
		defer first.Stop()
		provider = func() {
			first.Stop()
			active()
		}
	}
	type relayResult struct {
		err       error
		closePeer *websocket.Conn
	}
	done := make(chan relayResult, 2)
	relay := func(src, dst *websocket.Conn, filter func([]byte) ([]byte, error), received func()) {
		for {
			kind, b, err := src.Read(ctx)
			if err != nil {
				done <- relayResult{err: err, closePeer: dst}
				return
			}
			received()
			if filter != nil {
				b, err = filter(b)
				if err != nil {
					done <- relayResult{err: ErrInvalid}
					return
				}
				if b == nil {
					continue
				}
			}
			if err := dst.Write(ctx, kind, b); err != nil {
				done <- relayResult{err: err}
				return
			}
			// A slow write must not consume the idle time of the next frame.
			active()
		}
	}
	go relay(peer, client, t.Filter, provider)
	go relay(client, peer, t.Input, active)
	first := <-done
	err = first.err
	// The cause identifies a deadline. The relay error often does not, because
	// the library reports the connection that the cancellation closed.
	expired := errors.Is(context.Cause(ctx), context.DeadlineExceeded)
	// Record the initiating close before the handshake unblocks the other
	// relay. Its resulting transport error must not replace a normal close.
	if first.closePeer != nil && websocket.CloseStatus(err) == websocket.StatusNormalClosure {
		_ = first.closePeer.Close(websocket.StatusNormalClosure, "")
	}
	cancel(nil)
	<-done
	res := Result{Status: http.StatusSwitchingProtocols, Committed: true}
	switch {
	case errors.Is(err, ErrInvalid):
		res.Status, res.Code = 403, "policy_denied"
	case websocket.CloseStatus(err) == websocket.StatusNormalClosure:
	case expired:
		// A first-frame, idle or total deadline interrupts an established
		// session. It does not establish that the provider stopped generating
		// or charging, so the outcome stays unresolved and the session is never
		// replayed.
		res.Status, res.Code, res.Uncertain = 504, "timeout", true
	default:
		res.Status, res.Code, res.Uncertain = 502, "uncertain", true
	}
	return res
}
