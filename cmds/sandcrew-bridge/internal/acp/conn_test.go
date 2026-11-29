// SPDX-License-Identifier: Apache-2.0

package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

type recordingHandler struct {
	mu            sync.Mutex
	notifications []string
	malformed     []error
}

func (h *recordingHandler) HandleNotification(method string, _ json.RawMessage) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.notifications = append(h.notifications, method)
}

func (h *recordingHandler) HandleRequest(_ context.Context, method string, _ json.RawMessage) (any, error) {
	if method == "fs/read_text_file" {
		return nil, &RPCError{Code: CodeMethodNotFound, Message: "method not found"}
	}
	return map[string]string{"echo": method}, nil
}

func (h *recordingHandler) HandleMalformed(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.malformed = append(h.malformed, err)
}

func TestConn(t *testing.T) {
	agentOut, connIn := io.Pipe()
	connOut, agentIn := io.Pipe()
	handler := &recordingHandler{}
	conn := NewConn(agentOut, agentIn, handler)
	fromConn := bufio.NewScanner(connOut)
	send := func(line string) {
		t.Helper()
		if _, err := connIn.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	read := func() map[string]any {
		t.Helper()
		if !fromConn.Scan() {
			t.Fatal("no message from the connection")
		}
		var m map[string]any
		if err := json.Unmarshal(fromConn.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	// A call and its response, with a string ID echo.
	result := make(chan error, 1)
	var got struct{ OK bool }
	go func() { result <- conn.Call(context.Background(), "session/new", map[string]any{}, &got) }()
	request := read()
	if request["method"] != "session/new" || request["jsonrpc"] != "2.0" {
		t.Fatalf("request %v", request)
	}
	send(`{"jsonrpc":"2.0","id":"` + strings.TrimSpace(jsonText(request["id"])) + `","result":{"OK":true}}`)
	if err := <-result; err != nil || !got.OK {
		t.Fatalf("call: %v %v", err, got)
	}

	// A matched response without an outcome fails the call and reports a protocol error.
	go func() { result <- conn.Call(context.Background(), "session/set_mode", nil, nil) }()
	request = read()
	send(`{"jsonrpc":"2.0","id":` + jsonText(request["id"]) + `}`)
	err := <-result
	handler.mu.Lock()
	malformed := append([]error(nil), handler.malformed...)
	handler.malformed = nil
	handler.mu.Unlock()
	if err == nil || len(malformed) != 1 || malformed[0] != err {
		t.Fatalf("incomplete response: Call error = %v, malformed errors = %v", err, malformed)
	}

	// An explicit null is a result.
	var nullResult json.RawMessage
	go func() { result <- conn.Call(context.Background(), "session/set_mode", nil, &nullResult) }()
	request = read()
	send(`{"jsonrpc":"2.0","id":` + jsonText(request["id"]) + `,"result":null}`)
	if err := <-result; err != nil || string(nullResult) != "null" {
		t.Fatalf("null response: Call error = %v, result = %s", err, nullResult)
	}

	// An error response.
	go func() { result <- conn.Call(context.Background(), "session/set_mode", map[string]any{}, nil) }()
	request = read()
	send(`{"jsonrpc":"2.0","id":` + jsonText(request["id"]) + `,"error":{"code":-32602,"message":"bad"}}`)
	var rpcErr *RPCError
	if err := <-result; !errors.As(err, &rpcErr) || rpcErr.Code != CodeInvalidParams {
		t.Fatalf("error %v", err)
	}

	// Requests of the agent are answered; unsupported ones with an error.
	send(`{"jsonrpc":"2.0","id":7,"method":"fs/read_text_file","params":{}}`)
	if reply := read(); reply["error"].(map[string]any)["code"] != float64(CodeMethodNotFound) || reply["id"] != float64(7) {
		t.Fatalf("reply %v", reply)
	}
	send(`{"jsonrpc":"2.0","id":"x","method":"session/request_permission","params":{}}`)
	if reply := read(); reply["result"].(map[string]any)["echo"] != "session/request_permission" {
		t.Fatalf("reply %v", reply)
	}

	// Notifications, malformed lines and unknown responses.
	send(`{"jsonrpc":"2.0","method":"session/update","params":{}}`)
	send(`not json`)
	send(`{"jsonrpc":"1.0","method":"x"}`)
	send(`{"jsonrpc":"2.0","id":999,"result":{}}`)
	deadline := time.Now().Add(5 * time.Second)
	for {
		handler.mu.Lock()
		done := len(handler.notifications) == 1 && len(handler.malformed) == 3
		handler.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("notifications %v, malformed %v", handler.notifications, handler.malformed)
		}
		time.Sleep(time.Millisecond)
	}

	// A closed reader fails pending and later calls.
	go func() { result <- conn.Call(context.Background(), "session/prompt", map[string]any{}, nil) }()
	read()
	connIn.Close()
	if err := <-result; !errors.Is(err, ErrClosed) {
		t.Fatalf("pending call after close: %v", err)
	}
	<-conn.Done()
	if err := conn.Call(context.Background(), "x", nil, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("call after close: %v", err)
	}
}

func jsonText(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}

func TestBlockedWritesEndWithTheContext(t *testing.T) {
	agentOut, connIn := io.Pipe()
	defer connIn.Close()
	// Nobody reads the agent stdin, so every write blocks.
	connOut, agentIn := io.Pipe()
	defer connOut.Close()
	defer agentIn.Close()
	started := make(chan struct{})
	conn := NewConn(agentOut, &writeStarted{Writer: agentIn, started: started}, &recordingHandler{})
	defer conn.Close()

	acceptedCtx, cancelAccepted := context.WithCancel(context.Background())
	defer cancelAccepted()
	accepted := make(chan error, 1)
	go func() { accepted <- conn.Call(acceptedCtx, "session/set_mode", map[string]any{}, nil) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("writer did not accept the call")
	}
	cancelAccepted()
	select {
	case err := <-accepted:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("accepted Call() = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("accepted Call stayed blocked after caller cancellation")
	}

	call := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		return conn.Call(ctx, "session/set_mode", map[string]any{}, nil)
	}
	// The accepted write still owns the writer. A queued call and a
	// queued notification each return when their own deadline expires.
	if err := call(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Call() = %v, want the deadline error", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := conn.Notify(ctx, "session/cancel", map[string]any{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Notify() = %v, want the deadline error", err)
	}
	// The accepted request still reaches the agent whole and before a later
	// notification, even though its caller returned with a deadline error.
	lines := make(chan string, 2)
	go func() {
		scanner := bufio.NewScanner(connOut)
		for range 2 {
			if !scanner.Scan() {
				break
			}
			lines <- scanner.Text()
		}
		close(lines)
	}()
	followUpCtx, cancelFollowUp := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelFollowUp()
	if err := conn.Notify(followUpCtx, "session/cancel", nil); err != nil {
		t.Fatalf("follow-up Notify() = %v", err)
	}
	for _, want := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"session/set_mode","params":{}}`,
		`{"jsonrpc":"2.0","method":"session/cancel","params":null}`,
	} {
		select {
		case got := <-lines:
			if got != want {
				t.Fatalf("wire message = %q, want %q", got, want)
			}
		case <-followUpCtx.Done():
			t.Fatal("agent did not receive both newline-delimited messages")
		}
	}
}

type writeStarted struct {
	io.Writer
	started chan struct{}
	once    sync.Once
}

func (w *writeStarted) Write(data []byte) (int, error) {
	w.once.Do(func() { close(w.started) })
	return w.Writer.Write(data)
}

func TestAcceptedWritesEndWhenConnCloses(t *testing.T) {
	for _, method := range []string{"Call", "CallSent", "Notify"} {
		for _, closeBy := range []string{"explicit", "EOF"} {
			t.Run(method+"/"+closeBy, func(t *testing.T) {
				agentOut, connIn := io.Pipe()
				defer connIn.Close()
				connOut, agentIn := io.Pipe()
				defer connOut.Close()
				defer agentIn.Close()

				started := make(chan struct{})
				conn := NewConn(agentOut, &writeStarted{Writer: agentIn, started: started}, &recordingHandler{})
				defer conn.Close()

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				callbacks := 0
				result := make(chan error, 1)
				go func() {
					switch method {
					case "Call":
						result <- conn.Call(ctx, "session/set_mode", nil, nil)
					case "CallSent":
						result <- conn.CallSent(ctx, "session/set_mode", nil, nil, func() { callbacks++ })
					case "Notify":
						result <- conn.Notify(ctx, "session/cancel", nil)
					}
				}()

				select {
				case <-started:
				case <-time.After(5 * time.Second):
					t.Fatal("writer did not accept the message")
				}
				if closeBy == "explicit" {
					conn.Close()
				} else {
					connIn.Close()
					select {
					case <-conn.Done():
					case <-time.After(5 * time.Second):
						t.Fatal("reader did not report EOF")
					}
				}

				// The agent has not read from connOut, so the write is
				// still blocked when the caller returns.
				select {
				case err := <-result:
					if !errors.Is(err, ErrClosed) {
						t.Fatalf("%s() = %v, want ErrClosed", method, err)
					}
				case <-time.After(5 * time.Second):
					t.Fatalf("%s() stayed blocked after connection closure", method)
				}
				if method == "CallSent" && callbacks != 1 {
					t.Fatalf("CallSent callback ran %d times, want 1", callbacks)
				}
			})
		}
	}
}
