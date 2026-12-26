// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"bufio"
	"net"
	"slices"
	"testing"
	"time"
)

// An explicit null ID marks a request: it runs the request handler and gets a
// reply with a null ID. Only a message without an ID member is a notification.
func TestConnAnswersRequestsWithNullID(t *testing.T) {
	t.Parallel()
	const exchangeTimeout = 5 * time.Second
	agentOut, connIn := net.Pipe()
	t.Cleanup(func() { _ = agentOut.Close() })
	t.Cleanup(func() { _ = connIn.Close() })
	connOut, agentIn := net.Pipe()
	t.Cleanup(func() { _ = connOut.Close() })
	t.Cleanup(func() { _ = agentIn.Close() })
	handler := &requestRecordingHandler{}
	conn := NewConn(agentOut, agentIn, handler)
	t.Cleanup(conn.Close)
	fromConn := bufio.NewScanner(connOut)
	if err := connOut.SetReadDeadline(time.Now().Add(exchangeTimeout)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	if err := connIn.SetWriteDeadline(time.Now().Add(exchangeTimeout)); err != nil {
		t.Fatalf("set write deadline: %v", err)
	}
	send := func(line string) {
		t.Helper()
		if _, err := connIn.Write([]byte(line + "\n")); err != nil {
			t.Fatalf("send %s: %v", line, err)
		}
	}
	// The notification is handled on the reader before the request after it
	// is accepted, so it is recorded once the reply arrives.
	send(`{"jsonrpc":"2.0","method":"ok/notification"}`)
	send(`{"jsonrpc":"2.0","id":null,"method":"ok/null"}`)
	if !fromConn.Scan() {
		t.Fatalf("no reply to the null ID request: %v", fromConn.Err())
	}
	if got, want := fromConn.Text(), `{"jsonrpc":"2.0","id":null,"result":{"echo":"ok/null"}}`; got != want {
		t.Errorf("null ID reply = %s, want %s", got, want)
	}
	// A null ID still names no call of this connection: a response with it,
	// and a message that mixes it with a method and an outcome, stay
	// malformed and run no handler.
	send(`{"jsonrpc":"2.0","id":null,"result":{}}`)
	send(`{"jsonrpc":"2.0","id":null,"method":"bad/mixed","result":{}}`)
	send(`{"jsonrpc":"2.0","id":1,"method":"ok/number"}`)
	if !fromConn.Scan() {
		t.Fatalf("no reply to the numeric ID request: %v", fromConn.Err())
	}
	handler.checkMalformed(t,
		"acp: message without method or id",
		"acp: message with both method and response outcome",
	)
	handler.mu.Lock()
	notifications := slices.Clone(handler.notifications)
	handler.mu.Unlock()
	if !slices.Equal(notifications, []string{"ok/notification"}) {
		t.Errorf("notifications = %q, want only ok/notification", notifications)
	}
	handler.reqMu.Lock()
	requests := slices.Clone(handler.requests)
	handler.reqMu.Unlock()
	if !slices.Equal(requests, []string{"ok/null", "ok/number"}) {
		t.Errorf("requests = %q, want ok/null and ok/number", requests)
	}
}
