// SPDX-License-Identifier: Apache-2.0

package rpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

type recorder struct {
	events   []string
	requests chan *Request
}

func (r *recorder) Notify(method string, _ json.RawMessage) { r.events = append(r.events, method) }
func (r *recorder) Request(request *Request)                { r.requests <- request }

type peer struct {
	t    *testing.T
	conn *Conn
	in   *io.PipeWriter
	out  *bufio.Reader
	r    *recorder
}

func newPeer(t *testing.T) *peer {
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	r := &recorder{requests: make(chan *Request, 1)}
	p := &peer{t: t, conn: New(inReader, outWriter, r), in: inWriter, out: bufio.NewReader(outReader), r: r}
	t.Cleanup(func() { _ = inWriter.Close(); _ = outReader.Close(); <-p.conn.Done() })
	return p
}

func (p *peer) send(lines ...string) {
	p.t.Helper()
	if _, err := io.WriteString(p.in, strings.Join(lines, "\n")+"\n"); err != nil {
		p.t.Fatal(err)
	}
}

func (p *peer) read() string {
	p.t.Helper()
	line, err := p.out.ReadString('\n')
	if err != nil {
		p.t.Fatal(err)
	}
	return strings.TrimSpace(line)
}

// The function of a result runs before the next message, so that a session is
// known before its first event.
func TestResultRunsBeforeTheNextMessage(t *testing.T) {
	p := newPeer(t)
	done := make(chan error, 1)
	go func() {
		done <- p.conn.CallThen(t.Context(), "open", map[string]any{"a": 1}, func(json.RawMessage) error {
			p.r.events = append(p.r.events, "result")
			return nil
		})
	}()
	if got := p.read(); got != `{"jsonrpc":"2.0","id":1,"method":"open","params":{"a":1}}` {
		t.Errorf("request %s", got)
	}
	// Codex leaves jsonrpc out, and some agents return the ID as a text.
	p.send(`{"method":"before"}`, `a warning that is not JSON`, `{"id":"1","result":{}}`, `{"method":"after"}`, `{"id":7,"method":"ask"}`)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	request := <-p.r.requests
	if got := strings.Join(p.r.events, " "); got != "before result after" {
		t.Errorf("order %s", got)
	}
	request.Fail(CodeMethodNotFound, "no")
	request.Reply("ignored")
	if got := p.read(); got != `{"jsonrpc":"2.0","id":7,"error":{"code":-32601,"message":"no"}}` {
		t.Errorf("reply %s", got)
	}
}

func TestErrorHidesTheTextOfTheAgent(t *testing.T) {
	p := newPeer(t)
	done := make(chan error, 1)
	go func() { done <- p.conn.Call(t.Context(), "x", nil, nil) }()
	p.read()
	p.send(`{"id":1,"error":{"code":-32000,"message":"secret","data":{"a":1}}}`)
	err := <-done
	var refused *Error
	if !errors.As(err, &refused) || refused.Code != -32000 || strings.Contains(err.Error(), "secret") {
		t.Errorf("error %v", err)
	}
}

func TestCancelledCallIgnoresTheLateReply(t *testing.T) {
	p := newPeer(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- p.conn.CallThen(ctx, "x", nil, func(json.RawMessage) error {
			t.Error("the function ran after the end of the call")
			return nil
		})
	}()
	p.read()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
	p.send(`{"id":1,"result":{}}`, `{"id":2,"method":"ask"}`)
	<-p.r.requests
}

func TestEndOfTheStreamEndsTheCalls(t *testing.T) {
	p := newPeer(t)
	done := make(chan error, 1)
	go func() { done <- p.conn.Call(t.Context(), "x", nil, nil) }()
	p.read()
	if err := p.in.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrClosed) {
			t.Errorf("error %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the call still waits")
	}
	if err := p.conn.Call(t.Context(), "y", nil, nil); !errors.Is(err, ErrClosed) {
		t.Errorf("call after the end: %v", err)
	}
}
