// SPDX-License-Identifier: Apache-2.0

package native

import (
	"context"
	"errors"
	"net/http"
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
	peer, resp, err := websocket.Dial(dial, req.URL.String(), &websocket.DialOptions{
		HTTPClient: t.client(), HTTPHeader: req.Header, Subprotocols: []string{"realtime"},
	})
	if err != nil {
		if resp != nil {
			if resp.Body != nil {
				resp.Body.Close()
			}
			if resp.StatusCode >= 400 {
				return failure(resp.StatusCode, "upstream_failure", resp.StatusCode == 429 || resp.StatusCode >= 500)
			}
		}
		return Result{Status: 502, Code: "uncertain", Uncertain: true}
	}
	defer peer.CloseNow()
	client, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"realtime"}})
	if err != nil {
		return Result{Status: 400, Code: "invalid_upgrade", Committed: true}
	}
	defer client.CloseNow()
	peer.SetReadLimit(16 << 20)
	client.SetReadLimit(16 << 20)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type relayResult struct {
		err       error
		closePeer *websocket.Conn
	}
	done := make(chan relayResult, 2)
	relay := func(src, dst *websocket.Conn, filter func([]byte) ([]byte, error), timeout time.Duration) {
		for {
			read, stop := ctx, func() {}
			if timeout > 0 {
				read, stop = context.WithTimeout(ctx, timeout)
			}
			kind, b, err := src.Read(read)
			stop()
			if err != nil {
				done <- relayResult{err: err, closePeer: dst}
				return
			}
			timeout = t.Idle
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
		}
	}
	go relay(peer, client, t.Filter, t.First)
	go relay(client, peer, t.Input, 0)
	first := <-done
	err = first.err
	// Record the initiating close before the handshake unblocks the other
	// relay. Its resulting transport error must not replace a normal close.
	if first.closePeer != nil && websocket.CloseStatus(err) == websocket.StatusNormalClosure {
		_ = first.closePeer.Close(websocket.StatusNormalClosure, "")
	}
	cancel()
	<-done
	res := Result{Status: http.StatusSwitchingProtocols, Committed: true}
	switch {
	case errors.Is(err, ErrInvalid):
		res.Status, res.Code = 403, "policy_denied"
	case errors.Is(err, context.DeadlineExceeded):
		// An idle or total deadline interrupts an established session. It does
		// not establish that the provider stopped generating or charging, so
		// the outcome stays unresolved and the session is never replayed.
		res.Status, res.Code, res.Uncertain = 504, "timeout", true
	case websocket.CloseStatus(err) != websocket.StatusNormalClosure:
		res.Status, res.Code, res.Uncertain = 502, "uncertain", true
	}
	return res
}
