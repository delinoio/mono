// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type recordingHandler struct {
	mu            sync.Mutex
	notifications []string
	malformed     []error
}

func (h *recordingHandler) HandleNotification(method string, _ json.RawMessage, _ Sequence) {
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

func (h *recordingHandler) checkMalformed(t *testing.T, want ...string) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	var got []string
	for _, err := range h.malformed {
		got = append(got, err.Error())
	}
	if !slices.Equal(got, want) {
		t.Errorf("protocol diagnostics = %q, want %q", got, want)
	}
}

func TestConn(t *testing.T) {
	t.Parallel()
	const exchangeTimeout = 5 * time.Second
	agentOut, connIn := net.Pipe()
	t.Cleanup(func() { _ = agentOut.Close() })
	t.Cleanup(func() { _ = connIn.Close() })
	connOut, agentIn := net.Pipe()
	t.Cleanup(func() { _ = connOut.Close() })
	t.Cleanup(func() { _ = agentIn.Close() })
	handler := &recordingHandler{}
	conn := NewConn(agentOut, agentIn, handler)
	t.Cleanup(conn.Close)
	fromConn := bufio.NewScanner(connOut)
	send := func(exchange, line string) {
		t.Helper()
		if err := connIn.SetWriteDeadline(time.Now().Add(exchangeTimeout)); err != nil {
			t.Fatalf("%s: set write deadline: %v", exchange, err)
		}
		if _, err := connIn.Write([]byte(line + "\n")); err != nil {
			t.Fatalf("%s: send message: %v", exchange, err)
		}
	}
	read := func(exchange string) map[string]any {
		t.Helper()
		if err := connOut.SetReadDeadline(time.Now().Add(exchangeTimeout)); err != nil {
			t.Fatalf("%s: set read deadline: %v", exchange, err)
		}
		if !fromConn.Scan() {
			t.Fatalf("%s: no message from the connection (scan error: %v)", exchange, fromConn.Err())
		}
		var m map[string]any
		if err := json.Unmarshal(fromConn.Bytes(), &m); err != nil {
			t.Fatalf("%s: decode message: %v", exchange, err)
		}
		if m["jsonrpc"] != "2.0" {
			t.Fatalf("%s: unexpected JSON-RPC message: %v", exchange, m)
		}
		return m
	}

	result := make(chan error, 1)
	call := func(exchange, method string, params, dst any) map[string]any {
		t.Helper()
		go func() { result <- conn.Call(t.Context(), method, params, dst) }()
		request := read(exchange)
		if request["method"] != method || request["id"] == nil {
			t.Fatalf("%s: unexpected request: %v", exchange, request)
		}
		return request
	}
	awaitCall := func(exchange string) error {
		t.Helper()
		select {
		case err := <-result:
			return err
		case <-time.After(exchangeTimeout):
			t.Fatalf("%s: timed out waiting for the call result", exchange)
			return nil
		}
	}

	// A call and its response, with a string ID echo.
	const newSession = "session/new string ID"
	var got struct{ OK bool }
	request := call(newSession, "session/new", map[string]any{}, &got)
	send(newSession, `{"jsonrpc":"2.0","id":"`+strings.TrimSpace(jsonText(request["id"]))+`","result":{"OK":true}}`)
	if err := awaitCall(newSession); err != nil || !got.OK {
		t.Fatalf("%s: Call error = %v, result = %v", newSession, err, got)
	}

	// A matched response without an outcome fails the call and reports a protocol error.
	const incompleteResponse = "session/set_mode incomplete response"
	request = call(incompleteResponse, "session/set_mode", nil, nil)
	send(incompleteResponse, `{"jsonrpc":"2.0","id":`+jsonText(request["id"])+`}`)
	err := awaitCall(incompleteResponse)
	handler.mu.Lock()
	malformed := append([]error(nil), handler.malformed...)
	handler.malformed = nil
	handler.mu.Unlock()
	var reported *ReportedError
	if !errors.As(err, &reported) || len(malformed) != 1 || malformed[0] != reported.Err {
		t.Fatalf("%s: Call error = %v, malformed errors = %v", incompleteResponse, err, malformed)
	}

	// An explicit null is a result.
	const nullResponse = "session/set_mode null response"
	var nullResult json.RawMessage
	request = call(nullResponse, "session/set_mode", nil, &nullResult)
	send(nullResponse, `{"jsonrpc":"2.0","id":`+jsonText(request["id"])+`,"result":null}`)
	if err := awaitCall(nullResponse); err != nil || string(nullResult) != "null" {
		t.Fatalf("%s: Call error = %v, result = %s", nullResponse, err, nullResult)
	}

	// An error response.
	const errorResponse = "session/set_mode error response"
	request = call(errorResponse, "session/set_mode", map[string]any{}, nil)
	send(errorResponse, `{"jsonrpc":"2.0","id":`+jsonText(request["id"])+`,"error":{"code":-32602,"message":"bad"}}`)
	var rpcErr *RPCError
	if err := awaitCall(errorResponse); !errors.As(err, &rpcErr) || rpcErr.Code != CodeInvalidParams {
		t.Fatalf("%s: unexpected Call error: %v", errorResponse, err)
	}

	// Requests of the agent are answered; unsupported ones with an error.
	const readFile = "fs/read_text_file"
	send(readFile, `{"jsonrpc":"2.0","id":7,"method":"fs/read_text_file","params":{}}`)
	reply := read(readFile)
	replyError, _ := reply["error"].(map[string]any)
	if replyError["code"] != float64(CodeMethodNotFound) || reply["id"] != float64(7) {
		t.Fatalf("%s: unexpected reply: %v", readFile, reply)
	}

	const requestPermission = "session/request_permission"
	send(requestPermission, `{"jsonrpc":"2.0","id":"x","method":"session/request_permission","params":{}}`)
	reply = read(requestPermission)
	replyResult, _ := reply["result"].(map[string]any)
	if replyResult["echo"] != requestPermission || reply["id"] != "x" {
		t.Fatalf("%s: unexpected reply: %v", requestPermission, reply)
	}

	// Notifications, malformed lines and unknown responses.
	send("session/update", `{"jsonrpc":"2.0","method":"session/update","params":{}}`)
	send("invalid JSON", `not json`)
	send("unsupported JSON-RPC version", `{"jsonrpc":"1.0","method":"x"}`)
	send("unknown response ID", `{"jsonrpc":"2.0","id":999,"result":{}}`)
	deadline := time.Now().Add(exchangeTimeout)
	for {
		handler.mu.Lock()
		done := len(handler.notifications) == 1 && len(handler.malformed) == 3
		if !done && time.Now().After(deadline) {
			notifications := append([]string(nil), handler.notifications...)
			malformed := append([]error(nil), handler.malformed...)
			handler.mu.Unlock()
			t.Fatalf("waiting for recorded messages: notifications %v, malformed %v", notifications, malformed)
		}
		handler.mu.Unlock()
		if done {
			break
		}
		time.Sleep(time.Millisecond)
	}

	// A closed reader fails pending and later calls.
	const pendingCall = "pending session/prompt after close"
	call(pendingCall, "session/prompt", map[string]any{}, nil)
	_ = connIn.Close()
	if err := awaitCall(pendingCall); !errors.Is(err, ErrClosed) {
		t.Fatalf("%s: Call error = %v", pendingCall, err)
	}
	select {
	case <-conn.Done():
	case <-time.After(exchangeTimeout):
		t.Fatal("timed out waiting for the connection reader to stop after close")
	}
	go func() { result <- conn.Call(t.Context(), "x", nil, nil) }()
	if err := awaitCall("new call after close"); !errors.Is(err, ErrClosed) {
		t.Fatalf("new call after close: %v", err)
	}
}

func jsonText(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}

type cancelOnDone struct {
	context.Context
	cancel context.CancelFunc
}

func (c cancelOnDone) Done() <-chan struct{} {
	c.cancel()
	return c.Context.Done()
}

func TestSendsCanceledDuringWriterHandoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		agentOut, connIn := io.Pipe()
		defer connIn.Close()
		var wire bytes.Buffer
		conn := NewConn(agentOut, &wire, &recordingHandler{})
		defer conn.Close()
		synctest.Wait()

		// Cancel after the initial context check while the writer is ready
		// to receive. Repeat to exercise both ready cases in the select.
		for range 32 {
			ctx, cancel := context.WithCancel(t.Context())
			if err := conn.Call(cancelOnDone{ctx, cancel}, MethodSessionSetMode, nil, nil); !errors.Is(err, context.Canceled) {
				t.Errorf("Call() = %v, want context.Canceled", err)
			}
			ctx, cancel = context.WithCancel(t.Context())
			if err := conn.Notify(cancelOnDone{ctx, cancel}, MethodSessionCancel, nil); !errors.Is(err, context.Canceled) {
				t.Errorf("Notify() = %v, want context.Canceled", err)
			}
			synctest.Wait()
		}
		if err := conn.Notify(t.Context(), "follow-up", nil); err != nil {
			t.Fatal(err)
		}
		if got, want := wire.String(), `{"jsonrpc":"2.0","method":"follow-up","params":null}`+"\n"; got != want {
			t.Errorf("wire messages = %q, want %q", got, want)
		}
	})
}

// closeAtAdmission is a context that stays live and closes the connection at
// the second Err call, which is the admission check of the writer: send makes
// the first one before it queues the message.
type closeAtAdmission struct {
	context.Context
	calls *atomic.Int32
	close func()
}

func (c closeAtAdmission) Err() error {
	if c.calls.Add(1) == 2 {
		c.close()
	}
	return c.Context.Err()
}

func TestMessagesAreNotAdmittedAfterClosure(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"Call", "CallSent", "Notify"} {
		for _, closeBy := range []string{"explicit", "EOF"} {
			t.Run(method+"/"+closeBy, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					agentOut, connIn := io.Pipe()
					defer connIn.Close()
					var recorded bytes.Buffer
					conn := NewConn(agentOut, &recorded, &recordingHandler{})
					defer conn.Close()

					ctx := closeAtAdmission{Context: t.Context(), calls: new(atomic.Int32), close: func() {
						if closeBy == "explicit" {
							conn.Close()
							return
						}
						_ = connIn.Close()
						<-conn.ReadDone()
					}}
					var written bool
					var err error
					switch method {
					case "Call":
						err = conn.Call(ctx, MethodSessionSetMode, nil, nil)
					case "CallSent":
						err = conn.CallSent(ctx, MethodSessionSetMode, nil, nil, func(w bool) { written = w })
					case "Notify":
						err = conn.Notify(ctx, MethodSessionCancel, nil)
					}
					if !errors.Is(err, ErrClosed) {
						t.Errorf("%s() = %v, want ErrClosed", method, err)
					}
					if written {
						t.Error("CallSent reported a rejected request as written")
					}
					// The writer goroutine has ended its step when every
					// goroutine of the bubble blocks.
					synctest.Wait()
					if recorded.Len() != 0 {
						t.Errorf("wire = %q, want no bytes after closure", recorded.String())
					}
				})
			})
		}
	}
}

func TestCallDiscardsReplyBufferedAfterCancellation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		agentOut, connIn := io.Pipe()
		connOut, agentIn := io.Pipe()
		defer connIn.Close()
		defer connOut.Close()
		handler := &recordingHandler{}
		conn := NewConn(agentOut, agentIn, handler)
		defer conn.Close()
		fromConn := bufio.NewReader(connOut)

		for range 32 {
			ctx, cancel := context.WithCancel(t.Context())
			sent, release := make(chan struct{}), make(chan struct{})
			returned := make(chan error, 1)
			result := "unchanged"
			go func() {
				returned <- conn.CallSent(ctx, MethodSessionPrompt, nil, &result, func(bool) {
					close(sent)
					<-release
				})
			}()
			request, err := fromConn.ReadBytes('\n')
			var msg message
			if err != nil || json.Unmarshal(request, &msg) != nil || len(msg.ID) == 0 {
				cancel()
				close(release)
				t.Fatalf("invalid request %q: %v", request, err)
			}
			<-sent
			cancel()
			_, err = fmt.Fprintf(connIn, `{"jsonrpc":"2.0","id":%s,"result":"late"}`+"\n", msg.ID)
			synctest.Wait()
			close(release)
			if err != nil {
				t.Fatal(err)
			}
			if err := <-returned; !errors.Is(err, context.Canceled) || result != "unchanged" {
				t.Errorf("canceled CallSent() = %v, result = %q", err, result)
			}
		}
		handler.checkMalformed(t)
	})
}

func TestBlockedWritesEndWithTheContext(t *testing.T) {
	t.Parallel()
	// net.Pipe supports write deadlines, so a reply write cannot outlive the
	// follow-up deadline if the connection reader stops consuming.
	agentOut, connIn := net.Pipe()
	t.Cleanup(func() { _ = agentOut.Close() })
	t.Cleanup(func() { _ = connIn.Close() })
	// Nobody reads the agent stdin, so every write blocks.
	connOut, agentIn := io.Pipe()
	t.Cleanup(func() { _ = connOut.Close() })
	t.Cleanup(func() { _ = agentIn.Close() })
	started := make(chan struct{})
	handler := &recordingHandler{}
	conn := NewConn(agentOut, &writeStarted{Writer: agentIn, started: started}, handler)
	t.Cleanup(conn.Close)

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
	followUpDeadline, ok := followUpCtx.Deadline()
	if !ok {
		t.Fatal("follow-up context has no deadline")
	}
	if err := connIn.SetWriteDeadline(followUpDeadline); err != nil {
		t.Fatalf("set reply write deadline: %v", err)
	}
	for i, reply := range []string{
		`{"jsonrpc":"2.0","id":2,"result":null}`,
		`{"jsonrpc":"2.0","id":"1","error":{"code":-32602,"message":"bad"}}`,
		`{"jsonrpc":"2.0","id":"1","error":{"code":-32602,"message":"bad"}}`,
	} {
		if _, err := io.WriteString(connIn, reply+"\n"); err != nil {
			t.Fatalf("send response %d: %v", i, err)
		}
	}
	_ = connIn.Close()
	select {
	case <-conn.Done():
	case <-followUpCtx.Done():
		t.Fatal("connection reader did not stop")
	}
	handler.checkMalformed(t,
		"acp: response to unknown request 2",
		"acp: response to unknown request 1",
	)
}

func TestConnAbandonedRepliesOverOSPipes(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	agentOut, connIn := localPipe(t)
	connOut, agentIn := localPipe(t)
	handler := &recordingHandler{}
	conn := NewConn(agentOut, agentIn, handler)
	t.Cleanup(conn.Close)

	requests := make(chan string)
	go func() {
		defer close(requests)
		scanner := bufio.NewScanner(connOut)
		for scanner.Scan() {
			select {
			case requests <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	readID := func() string {
		t.Helper()
		select {
		case line := <-requests:
			var request message
			if err := json.Unmarshal([]byte(line), &request); err != nil || request.Method != "session/set_mode" || len(request.ID) == 0 {
				t.Fatalf("invalid request %q: %v", line, err)
			}
			return string(request.ID)
		case <-ctx.Done():
			t.Fatal("agent did not receive the request")
			return ""
		}
	}
	sendReply := func(id, outcome string) {
		t.Helper()
		if _, err := fmt.Fprintf(connIn, `{"jsonrpc":"2.0","id":%s%s}`+"\n", id, outcome); err != nil {
			t.Fatalf("send reply for request %s: %v", id, err)
		}
	}
	result := make(chan error, 1)
	awaitResult := func() error {
		t.Helper()
		select {
		case err := <-result:
			return err
		case <-ctx.Done():
			t.Fatal("call did not return")
			return nil
		}
	}
	cancelCall := func() string {
		t.Helper()
		callCtx, cancelRequest := context.WithCancel(ctx)
		defer cancelRequest()
		written := make(chan struct{})
		go func() {
			result <- conn.CallSent(callCtx, "session/set_mode", nil, nil, func(bool) { close(written) })
		}()
		id := readID()
		select {
		case <-written:
		case <-ctx.Done():
			t.Fatalf("write did not complete for request %s", id)
		}
		cancelRequest()
		if err := awaitResult(); !errors.Is(err, context.Canceled) {
			t.Fatalf("request %s returned %v, want context.Canceled", id, err)
		}
		return id
	}
	checkFollowUp := func(phase string) {
		t.Helper()
		var got struct{ OK bool }
		go func() { result <- conn.Call(ctx, "session/set_mode", nil, &got) }()
		sendReply(readID(), `,"result":{"OK":true}`)
		if err := awaitResult(); err != nil || !got.OK {
			t.Fatalf("follow-up call %s returned %v with result %v", phase, err, got)
		}
	}

	id := cancelCall()
	sendReply(id, "")
	sendReply(id, `,"result":null,"error":{"code":-32602,"message":"bad"}`)
	sendReply(id, `,"error":{"code":-32602}`)
	sendReply(id, `,"error":null`)
	sendReply(id, `,"result":null`)
	sendReply(id, `,"result":null`)
	// A pipe write can finish before the reader dispatches the reply. Wait
	// for a later reply before more cancellations can evict the first ID.
	checkFollowUp("before eviction")

	const capacity = 256
	ids := make([]string, capacity+1)
	for i := range ids {
		ids[i] = cancelCall()
	}
	sendReply(ids[0], `,"result":null`)
	sendReply(ids[1], `,"result":null`)
	sendReply(ids[capacity], `,"result":null`)
	sendReply("9999", `,"result":null`)

	checkFollowUp("after eviction")

	// Close clears retained IDs even while the reader can still drain input.
	conn.Close()
	sendReply(ids[2], `,"result":null`)
	_ = connIn.Close()
	select {
	case <-conn.ReadDone():
	case <-ctx.Done():
		t.Fatal("connection reader did not stop")
	}
	handler.checkMalformed(t,
		"acp: response to request "+id+" without result or error",
		"acp: response to request "+id+" with both result and error",
		"acp: response to request "+id+" with invalid error object",
		"acp: response to request "+id+" with invalid error object",
		"acp: response to unknown request "+id,
		"acp: response to unknown request "+ids[0],
		"acp: response to unknown request 9999",
		"acp: response to unknown request "+ids[2],
	)
}

func localPipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	t.Cleanup(func() { _ = w.Close() })
	return r, w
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

type heldWriteResult struct {
	io.Writer
	release <-chan struct{}
}

func (w heldWriteResult) Write(data []byte) (int, error) {
	n, err := w.Writer.Write(data)
	<-w.release
	return n, err
}

func TestCallResponseWhenEOFWinsWriteCompletion(t *testing.T) {
	t.Parallel()
	t.Run("live caller", func(t *testing.T) {
		checkCallResponseWhenEOFWinsWriteCompletion(t, false)
	})
	t.Run("canceled caller", func(t *testing.T) {
		checkCallResponseWhenEOFWinsWriteCompletion(t, true)
	})
}

func checkCallResponseWhenEOFWinsWriteCompletion(t *testing.T, cancelBeforeDecode bool) {
	t.Helper()
	reader, agentOut := net.Pipe()
	writer, agentIn := net.Pipe()
	defer reader.Close()
	defer agentOut.Close()
	defer writer.Close()
	defer agentIn.Close()
	deadline := time.Now().Add(5 * time.Second)
	if err := agentIn.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := agentOut.SetWriteDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	defer close(release)
	conn := NewConn(reader, heldWriteResult{writer, release}, &recordingHandler{})
	defer conn.Close()

	var result PromptResponse
	returned := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var written atomic.Bool
	go func() {
		returned <- conn.CallSent(ctx, MethodSessionPrompt, nil, &result, func(w bool) {
			written.Store(w)
			// EOF has already ended the wait for the held write.
			if cancelBeforeDecode {
				cancel()
			}
		})
	}()
	request, err := bufio.NewReader(agentIn).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var msg message
	if err := json.Unmarshal(request, &msg); err != nil {
		t.Fatal(err)
	}
	if _, err := agentOut.Write([]byte(`{"jsonrpc":"2.0","id":` + string(msg.ID) + `,"result":{"stopReason":"end_turn"}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	agentOut.Close()
	select {
	case err := <-returned:
		if cancelBeforeDecode {
			if !errors.Is(err, context.Canceled) || result.StopReason != "" {
				t.Fatalf("canceled CallSent() = %v, result = %+v", err, result)
			}
		} else if err != nil || result.StopReason != "end_turn" {
			t.Fatalf("CallSent() = %v, result = %+v", err, result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Call did not return after EOF")
	}
	// The reply proves that the agent received the request, although EOF
	// ended the wait for the write.
	if !written.Load() {
		t.Fatal("CallSent reported the request as not written although the agent replied")
	}
}

func TestAcceptedWritesEndWhenConnCloses(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"Call", "CallSent", "Notify"} {
		for _, closeBy := range []string{"explicit", "EOF"} {
			t.Run(method+"/"+closeBy, func(t *testing.T) {
				agentOut, connIn := io.Pipe()
				t.Cleanup(func() { _ = agentOut.Close() })
				t.Cleanup(func() { _ = connIn.Close() })
				connOut, agentIn := io.Pipe()
				t.Cleanup(func() { _ = connOut.Close() })
				t.Cleanup(func() { _ = agentIn.Close() })

				started := make(chan struct{})
				conn := NewConn(agentOut, &writeStarted{Writer: agentIn, started: started}, &recordingHandler{})
				t.Cleanup(conn.Close)

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				callbacks := 0
				var written bool
				result := make(chan error, 1)
				go func() {
					switch method {
					case "Call":
						result <- conn.Call(ctx, "session/set_mode", nil, nil)
					case "CallSent":
						result <- conn.CallSent(ctx, "session/set_mode", nil, nil, func(w bool) { callbacks++; written = w })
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
				// The write is blocked and nothing replied: the request
				// is not known to have reached the agent.
				if method == "CallSent" && written {
					t.Fatal("CallSent reported a blocked write as written")
				}
			})
		}
	}
}

func TestWriteFailureClosesConnAndDrainsReader(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		reader, adapterOut := io.Pipe()
		adapterIn, writer := io.Pipe()
		defer adapterOut.Close()
		defer adapterIn.Close()
		handler := &recordingHandler{}
		conn := NewConn(reader, writer, handler)
		defer conn.Close()

		pending := make(chan error, 1)
		go func() { pending <- conn.Call(t.Context(), "session/prompt", nil, nil) }()
		line, err := bufio.NewReader(adapterIn).ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var request message
		if err := json.Unmarshal(line, &request); err != nil {
			t.Fatal(err)
		}

		writeErr := errors.New("adapter input failed")
		adapterIn.CloseWithError(writeErr)
		if err := conn.Call(t.Context(), "session/set_mode", nil, nil); !errors.Is(err, ErrClosed) {
			t.Fatalf("failed write returned %v, want ErrClosed", err)
		}
		synctest.Wait()
		select {
		case <-conn.Done():
		default:
			t.Fatal("connection is still active after the write failure")
		}
		select {
		case err := <-pending:
			if !errors.Is(err, ErrClosed) {
				t.Fatalf("pending call returned %v, want ErrClosed", err)
			}
		default:
			t.Fatal("pending call is still waiting for its reply")
		}
		if err := conn.Notify(t.Context(), "session/cancel", nil); !errors.Is(err, ErrClosed) {
			t.Fatalf("notification on failed connection returned %v, want ErrClosed", err)
		}
		select {
		case <-conn.ReadDone():
			t.Fatal("reader stopped before the adapter closed stdout")
		default:
		}

		buffered := `{"jsonrpc":"2.0","id":` + string(request.ID) + `,"result":{}}` + "\n" +
			`{"jsonrpc":"2.0","method":"session/update","params":{}}` + "\n"
		if _, err := io.WriteString(adapterOut, buffered); err != nil {
			t.Fatal(err)
		}
		adapterOut.Close()
		<-conn.Drained()
		if err := conn.Err(); !errors.Is(err, writeErr) {
			t.Fatalf("connection error after EOF = %v, want %v", err, writeErr)
		}
		handler.checkMalformed(t)
		if !slices.Equal(handler.notifications, []string{"session/update"}) {
			t.Fatalf("reader did not drain the notification: %v", handler.notifications)
		}
	})
}

func TestConcurrentTransportFailuresKeepFirstError(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		reader, adapterOut := io.Pipe()
		adapterIn, writer := io.Pipe()
		defer adapterOut.Close()
		defer adapterIn.Close()
		conn := NewConn(reader, writer, &recordingHandler{})
		defer conn.Close()

		pending := make(chan error, 1)
		go func() { pending <- conn.Call(t.Context(), "session/prompt", nil, nil) }()
		synctest.Wait()

		readErr := errors.New("adapter output failed")
		writeErr := errors.New("adapter input failed")
		go adapterOut.CloseWithError(readErr)
		go adapterIn.CloseWithError(writeErr)
		<-conn.Done()
		first := conn.Err()
		if !errors.Is(first, readErr) && !errors.Is(first, writeErr) {
			t.Fatalf("unexpected terminal error: %v", first)
		}
		synctest.Wait()
		if err := conn.Err(); err != first {
			t.Fatalf("terminal error changed from %v to %v", first, err)
		}
		if err := <-pending; !errors.Is(err, ErrClosed) {
			t.Fatalf("call returned %v, want ErrClosed", err)
		}
	})
}

func TestTransportFailureOrder(t *testing.T) {
	t.Parallel()

	readErr := errors.New("adapter output failed")
	writeErr := errors.New("adapter input failed")
	for _, tc := range []struct {
		name         string
		firstIsRead  bool
		first, other error
	}{
		{name: "read failure first", firstIsRead: true, first: readErr, other: writeErr},
		{name: "write failure first", firstIsRead: false, first: writeErr, other: readErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				reader, adapterOut := io.Pipe()
				adapterIn, writer := io.Pipe()
				defer adapterOut.Close()
				defer adapterIn.Close()
				conn := NewConn(reader, writer, &recordingHandler{})
				defer conn.Close()

				pending := make(chan error, 1)
				go func() { pending <- conn.Call(t.Context(), "session/prompt", nil, nil) }()
				synctest.Wait()

				fail := func(isRead bool, err error) {
					if isRead {
						adapterOut.CloseWithError(err)
					} else {
						adapterIn.CloseWithError(err)
					}
				}
				// Fail one pipe and wait until the connection has settled on
				// that error before the other pipe fails.
				fail(tc.firstIsRead, tc.first)
				<-conn.Done()
				synctest.Wait()
				if err := conn.Err(); !errors.Is(err, tc.first) {
					t.Fatalf("terminal error after first failure = %v, want %v", err, tc.first)
				}
				fail(!tc.firstIsRead, tc.other)
				synctest.Wait()
				if err := conn.Err(); !errors.Is(err, tc.first) || errors.Is(err, tc.other) {
					t.Fatalf("terminal error after second failure = %v, want %v", err, tc.first)
				}
				if err := <-pending; !errors.Is(err, ErrClosed) {
					t.Fatalf("pending call returned %v, want ErrClosed", err)
				}
			})
		})
	}
}

func TestConnRejectsEnvelopesMixingMethodAndOutcome(t *testing.T) {
	t.Parallel()
	const exchangeTimeout = 5 * time.Second
	const mixedDiagnostic = "acp: message with both method and response outcome"
	for _, outcome := range []string{`"result":{}`, `"error":{"code":-32603,"message":"x"}`} {
		t.Run("outstanding call "+outcome, func(t *testing.T) {
			t.Parallel()
			agentOut, connIn := net.Pipe()
			t.Cleanup(func() { _ = agentOut.Close() })
			t.Cleanup(func() { _ = connIn.Close() })
			connOut, agentIn := net.Pipe()
			t.Cleanup(func() { _ = connOut.Close() })
			t.Cleanup(func() { _ = agentIn.Close() })
			handler := &recordingHandler{}
			conn := NewConn(agentOut, agentIn, handler)
			t.Cleanup(conn.Close)
			fromConn := bufio.NewScanner(connOut)

			result := make(chan error, 1)
			go func() { result <- conn.Call(t.Context(), "session/prompt", nil, nil) }()
			if err := connOut.SetReadDeadline(time.Now().Add(exchangeTimeout)); err != nil {
				t.Fatalf("set read deadline: %v", err)
			}
			if !fromConn.Scan() {
				t.Fatalf("no request from the connection: %v", fromConn.Err())
			}
			var request map[string]any
			if err := json.Unmarshal(fromConn.Bytes(), &request); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			line := `{"jsonrpc":"2.0","id":` + jsonText(request["id"]) + `,"method":"fs/read_text_file",` + outcome + `}` + "\n"
			if err := connIn.SetWriteDeadline(time.Now().Add(exchangeTimeout)); err != nil {
				t.Fatalf("set write deadline: %v", err)
			}
			if _, err := connIn.Write([]byte(line)); err != nil {
				t.Fatalf("send mixed message: %v", err)
			}
			select {
			case err := <-result:
				if err == nil || err.Error() != mixedDiagnostic {
					t.Fatalf("Call error = %v, want %q", err, mixedDiagnostic)
				}
			case <-time.After(exchangeTimeout):
				t.Fatal("timed out waiting for the call to fail")
			}
			handler.checkMalformed(t, mixedDiagnostic)
			// The request handler would have answered with a reply on the wire.
			if err := connOut.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
				t.Fatalf("set read deadline: %v", err)
			}
			if fromConn.Scan() {
				t.Fatalf("unexpected message after mixed envelope: %s", fromConn.Text())
			}
		})
	}

	t.Run("without ID", func(t *testing.T) {
		t.Parallel()
		agentOut, connIn := net.Pipe()
		t.Cleanup(func() { _ = agentOut.Close() })
		t.Cleanup(func() { _ = connIn.Close() })
		connOut, agentIn := net.Pipe()
		t.Cleanup(func() { _ = connOut.Close() })
		t.Cleanup(func() { _ = agentIn.Close() })
		handler := &recordingHandler{}
		conn := NewConn(agentOut, agentIn, handler)
		t.Cleanup(conn.Close)
		go func() { _, _ = io.Copy(io.Discard, connOut) }()

		write := func(line string) {
			t.Helper()
			if err := connIn.SetWriteDeadline(time.Now().Add(exchangeTimeout)); err != nil {
				t.Fatalf("set write deadline: %v", err)
			}
			if _, err := connIn.Write([]byte(line + "\n")); err != nil {
				t.Fatalf("send message: %v", err)
			}
		}
		write(`{"jsonrpc":"2.0","method":"session/update","result":{}}`)
		// The valid notification control is delivered after the mixed one.
		write(`{"jsonrpc":"2.0","method":"session/update","params":{}}`)
		deadline := time.Now().Add(exchangeTimeout)
		for {
			handler.mu.Lock()
			notifications := len(handler.notifications)
			handler.mu.Unlock()
			if notifications == 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for the valid notification")
			}
			time.Sleep(time.Millisecond)
		}
		handler.checkMalformed(t, mixedDiagnostic)
	})
}

func TestConnFailsPendingCallOnReplyWithInvalidVersion(t *testing.T) {
	t.Parallel()
	const exchangeTimeout = 5 * time.Second
	const versionDiagnostic = "acp: message without jsonrpc 2.0"
	for _, tc := range []struct {
		name  string
		reply string
	}{
		{"missing version", `{"id":%s,"result":{"stopReason":"end_turn"}}`},
		{"wrong version", `{"jsonrpc":"1.0","id":%s,"result":{"stopReason":"end_turn"}}`},
		{"wrong version error", `{"jsonrpc":"1.0","id":%s,"error":{"code":-32603,"message":"x"}}`},
		{"missing version without outcome", `{"id":%s}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agentOut, connIn := net.Pipe()
			t.Cleanup(func() { _ = agentOut.Close() })
			t.Cleanup(func() { _ = connIn.Close() })
			connOut, agentIn := net.Pipe()
			t.Cleanup(func() { _ = connOut.Close() })
			t.Cleanup(func() { _ = agentIn.Close() })
			handler := &recordingHandler{}
			conn := NewConn(agentOut, agentIn, handler)
			t.Cleanup(conn.Close)
			fromConn := bufio.NewScanner(connOut)

			result := make(chan error, 1)
			go func() { result <- conn.Call(t.Context(), "session/prompt", nil, nil) }()
			if err := connOut.SetReadDeadline(time.Now().Add(exchangeTimeout)); err != nil {
				t.Fatalf("set read deadline: %v", err)
			}
			if !fromConn.Scan() {
				t.Fatalf("no request from the connection: %v", fromConn.Err())
			}
			var request map[string]any
			if err := json.Unmarshal(fromConn.Bytes(), &request); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			line := fmt.Sprintf(tc.reply, jsonText(request["id"])) + "\n"
			if err := connIn.SetWriteDeadline(time.Now().Add(exchangeTimeout)); err != nil {
				t.Fatalf("set write deadline: %v", err)
			}
			if _, err := connIn.Write([]byte(line)); err != nil {
				t.Fatalf("send reply: %v", err)
			}
			var err error
			select {
			case err = <-result:
			case <-time.After(exchangeTimeout):
				t.Fatal("timed out waiting for the call to fail")
			}
			var reported *ReportedError
			if !errors.As(err, &reported) || reported.Error() != versionDiagnostic {
				t.Fatalf("Call error = %v, want ReportedError %q", err, versionDiagnostic)
			}
			handler.mu.Lock()
			malformed := append([]error(nil), handler.malformed...)
			handler.mu.Unlock()
			if len(malformed) != 1 || malformed[0].Error() != versionDiagnostic {
				t.Fatalf("protocol diagnostics = %v, want %q once", malformed, versionDiagnostic)
			}
			if reported.Err != malformed[0] {
				t.Fatalf("Call error wraps %v, want the reported diagnostic %v", reported.Err, malformed[0])
			}
		})
	}
}

func TestConnKeepsPendingCallForInvalidVersionRequest(t *testing.T) {
	t.Parallel()
	const exchangeTimeout = 5 * time.Second
	const versionDiagnostic = "acp: message without jsonrpc 2.0"
	agentOut, connIn := net.Pipe()
	t.Cleanup(func() { _ = agentOut.Close() })
	t.Cleanup(func() { _ = connIn.Close() })
	connOut, agentIn := net.Pipe()
	t.Cleanup(func() { _ = connOut.Close() })
	t.Cleanup(func() { _ = agentIn.Close() })
	handler := &recordingHandler{}
	conn := NewConn(agentOut, agentIn, handler)
	t.Cleanup(conn.Close)
	fromConn := bufio.NewScanner(connOut)

	result := make(chan error, 1)
	go func() { result <- conn.Call(t.Context(), "session/prompt", nil, nil) }()
	if err := connOut.SetReadDeadline(time.Now().Add(exchangeTimeout)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	if !fromConn.Scan() {
		t.Fatalf("no request from the connection: %v", fromConn.Err())
	}
	var request map[string]any
	if err := json.Unmarshal(fromConn.Bytes(), &request); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	id := jsonText(request["id"])
	lines := `{"jsonrpc":"1.0","id":` + id + `,"method":"fs/read_text_file"}` + "\n" +
		`{"jsonrpc":"2.0","id":` + id + `,"result":{"stopReason":"end_turn"}}` + "\n"
	if err := connIn.SetWriteDeadline(time.Now().Add(exchangeTimeout)); err != nil {
		t.Fatalf("set write deadline: %v", err)
	}
	if _, err := connIn.Write([]byte(lines)); err != nil {
		t.Fatalf("send messages: %v", err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("Call error = %v, want the valid reply outcome", err)
		}
	case <-time.After(exchangeTimeout):
		t.Fatal("timed out waiting for the valid reply")
	}
	handler.checkMalformed(t, versionDiagnostic)
}

// blockingMalformedHandler holds HandleMalformed until Release is called.
type blockingMalformedHandler struct {
	recordingHandler
	started     chan struct{}
	release     chan struct{}
	once        sync.Once
	releaseOnce sync.Once
}

func newBlockingMalformedHandler() *blockingMalformedHandler {
	return &blockingMalformedHandler{started: make(chan struct{}), release: make(chan struct{})}
}

// Release unblocks HandleMalformed. It is idempotent, so a test can release
// on its success path and again from a deferred call that also covers early
// failures.
func (h *blockingMalformedHandler) Release() {
	h.releaseOnce.Do(func() { close(h.release) })
}

// waitStarted waits a bounded time until HandleMalformed has been entered.
func (h *blockingMalformedHandler) waitStarted(t *testing.T) {
	t.Helper()
	select {
	case <-h.started:
	case <-time.After(5 * time.Second):
		t.Fatal("malformed reply was not reported")
	}
}

// writeReply writes data to the pipe writer in a goroutine. io.Pipe has no
// write deadline and blocks until the reader consumes the data, so a reader
// that stops reading would otherwise hang the test. On timeout the pipe is
// closed, which also releases the pending write, and the test fails.
func writeReply(t *testing.T, w *io.PipeWriter, data string) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := w.Write([]byte(data))
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		w.Close()
		<-done
		t.Fatal("timed out writing the reply to the connection")
	}
}

func (h *blockingMalformedHandler) HandleMalformed(err error) {
	h.recordingHandler.HandleMalformed(err)
	h.once.Do(func() { close(h.started) })
	<-h.release
}

// failSecondWrite accepts the first write and fails the following ones.
type failSecondWrite struct {
	mu     sync.Mutex
	writes int
}

func (w *failSecondWrite) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes++
	if w.writes > 1 {
		return 0, errors.New("write failed")
	}
	return len(data), nil
}

func TestCallReleasedWhenClosureOverlapsMalformedReplyReport(t *testing.T) {
	t.Parallel()
	closures := []struct {
		name  string
		close func(t *testing.T, conn *Conn)
	}{
		{"Close", func(_ *testing.T, conn *Conn) { conn.Close() }},
		{"write failure", func(t *testing.T, conn *Conn) {
			// The connection reports the failed write and closes.
			if err := conn.Notify(t.Context(), "session/cancel", nil); err == nil {
				t.Error("Notify() succeeded, want write failure")
			}
		}},
	}
	for _, tc := range closures {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reader, agentOut := io.Pipe()
			defer reader.Close()
			defer agentOut.Close()
			handler := newBlockingMalformedHandler()
			conn := NewConn(reader, &failSecondWrite{}, handler)
			defer conn.Close()
			// Registered last so it runs first: a failing assertion must not
			// leave the reader goroutine blocked in the callback.
			defer handler.Release()

			returned := make(chan error, 1)
			go func() { returned <- conn.Call(t.Context(), "session/prompt", nil, nil) }()
			// The first request has ID 1. Its reply carries both outcomes, so the
			// reader reports it to the blocked handler after removing the call
			// from the pending set.
			waitForPending(t, conn, "1")
			writeReply(t, agentOut, `{"jsonrpc":"2.0","id":1,"result":{},"error":{"code":1,"message":"x"}}`+"\n")
			handler.waitStarted(t)
			tc.close(t, conn)
			select {
			case err := <-returned:
				if !errors.Is(err, ErrClosed) {
					t.Fatalf("Call() = %v, want ErrClosed", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Call still waits for the malformed-reply callback after closure")
			}
			handler.Release()
			agentOut.Close()
			select {
			case <-conn.Drained():
			case <-time.After(5 * time.Second):
				t.Fatal("connection did not drain after the callback returned")
			}
		})
	}
}

// waitForPending waits until the call with id has been registered and sent.
func waitForPending(t *testing.T, conn *Conn, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn.mu.Lock()
		_, ok := conn.pending[id]
		conn.mu.Unlock()
		if ok {
			// The writer goroutine hands the request over before the caller
			// waits; a short settle keeps the reply behind the request.
			time.Sleep(20 * time.Millisecond)
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("call did not register")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestCallKeepsMalformedReplyErrorWithoutClosure(t *testing.T) {
	t.Parallel()
	reader, agentOut := io.Pipe()
	defer reader.Close()
	defer agentOut.Close()
	handler := newBlockingMalformedHandler()
	conn := NewConn(reader, io.Discard, handler)
	defer conn.Close()
	// Registered last so it runs first: a failing assertion must not leave the
	// reader goroutine blocked in the callback.
	defer handler.Release()
	returned := make(chan error, 1)
	go func() { returned <- conn.Call(t.Context(), "session/prompt", nil, nil) }()
	waitForPending(t, conn, "1")
	writeReply(t, agentOut, `{"jsonrpc":"2.0","id":1,"result":{},"error":{"code":1,"message":"x"}}`+"\n")
	handler.waitStarted(t)
	select {
	case err := <-returned:
		t.Fatalf("Call() returned %v before the callback finished", err)
	case <-time.After(50 * time.Millisecond):
	}
	handler.Release()
	select {
	case err := <-returned:
		if err == nil || !strings.Contains(err.Error(), "both result and error") {
			t.Fatalf("Call() = %v, want the protocol error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Call did not return after the callback")
	}
}

func TestSupportsResumeRequiresObject(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		json string
		want bool
	}{
		{"object", `{"sessionCapabilities":{"resume":{}}}`, true},
		{"object with fields", `{"sessionCapabilities":{"resume":{"x":1}}}`, true},
		{"omitted", `{"sessionCapabilities":{}}`, false},
		{"null", `{"sessionCapabilities":{"resume":null}}`, false},
		{"true", `{"sessionCapabilities":{"resume":true}}`, false},
		{"false", `{"sessionCapabilities":{"resume":false}}`, false},
		{"string", `{"sessionCapabilities":{"resume":"yes"}}`, false},
		{"number", `{"sessionCapabilities":{"resume":1}}`, false},
		{"array", `{"sessionCapabilities":{"resume":[{}]}}`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var caps AgentCapabilities
			if err := json.Unmarshal([]byte(tc.json), &caps); err != nil {
				t.Fatal(err)
			}
			if got := caps.SessionCapabilities.SupportsResume(); got != tc.want {
				t.Fatalf("SupportsResume = %v, want %v", got, tc.want)
			}
		})
	}
}

// requestRecordingHandler records the method names that reach HandleRequest.
type requestRecordingHandler struct {
	recordingHandler
	reqMu    sync.Mutex
	requests []string
}

func (h *requestRecordingHandler) HandleRequest(ctx context.Context, method string, params json.RawMessage) (any, error) {
	h.reqMu.Lock()
	h.requests = append(h.requests, method)
	h.reqMu.Unlock()
	return h.recordingHandler.HandleRequest(ctx, method, params)
}

// admittingHandler binds each request to the number of notifications that the
// reader handled before it.
type admittingHandler struct {
	recordingHandler
	got chan admission
}

// admission is the notification count that AdmitRequest bound to one request.
type admission struct {
	method        string
	notifications int
}

type admittedKey struct{}

func (h *admittingHandler) AdmitRequest(ctx context.Context, method string) context.Context {
	h.mu.Lock()
	defer h.mu.Unlock()
	return context.WithValue(ctx, admittedKey{}, admission{method: method, notifications: len(h.notifications)})
}

func (h *admittingHandler) HandleRequest(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
	h.got <- ctx.Value(admittedKey{}).(admission)
	return struct{}{}, nil
}

func TestConnAdmitsRequestsOnTheReaderInMessageOrder(t *testing.T) {
	t.Parallel()
	agentOut, connIn := net.Pipe()
	t.Cleanup(func() { _ = agentOut.Close() })
	t.Cleanup(func() { _ = connIn.Close() })
	connOut, agentIn := net.Pipe()
	t.Cleanup(func() { _ = connOut.Close() })
	t.Cleanup(func() { _ = agentIn.Close() })
	handler := &admittingHandler{got: make(chan admission, 2)}
	conn := NewConn(agentOut, agentIn, handler)
	t.Cleanup(conn.Close)
	go func() { _, _ = io.Copy(io.Discard, connOut) }()
	for _, line := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"first"}`,
		`{"jsonrpc":"2.0","method":"note"}`,
		`{"jsonrpc":"2.0","id":2,"method":"second"}`,
	} {
		if _, err := connIn.Write([]byte(line + "\n")); err != nil {
			t.Fatalf("send %s: %v", line, err)
		}
	}
	// HandleRequest runs on one goroutine per request, so the two requests
	// reach the channel in scheduler order. Key the results by method: the
	// property under test is the count that AdmitRequest bound on the reader,
	// not the order in which the handler goroutines finish.
	want := map[string]int{"first": 0, "second": 1}
	got := make(map[string]int, len(want))
	for range want {
		select {
		case a := <-handler.got:
			got[a.method] = a.notifications
		case <-time.After(5 * time.Second):
			t.Fatalf("admitted %v, want %v", got, want)
		}
	}
	for method, notifications := range want {
		if got[method] != notifications {
			t.Errorf("request %q admitted after %d notifications, want %d", method, got[method], notifications)
		}
	}
}

func TestConnRejectsMethodMessagesWithInvalidIDTypes(t *testing.T) {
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
	// Invalid IDs are rejected before any handler runs; the connection keeps
	// reading, so the valid messages after them are still dispatched.
	send(`{"jsonrpc":"2.0","id":{"a":1},"method":"bad/object"}`)
	send(`{"jsonrpc":"2.0","id":[1],"method":"bad/array"}`)
	send(`{"jsonrpc":"2.0","id":true,"method":"bad/bool"}`)
	send(`{"jsonrpc":"2.0","id":"abc","method":"ok/string"}`)
	if !fromConn.Scan() {
		t.Fatalf("no reply to the string ID request: %v", fromConn.Err())
	}
	if got, want := fromConn.Text(), `{"jsonrpc":"2.0","id":"abc","result":{"echo":"ok/string"}}`; got != want {
		t.Errorf("string ID reply = %s, want %s", got, want)
	}
	send(`{"jsonrpc":"2.0","id":7,"method":"ok/number"}`)
	if !fromConn.Scan() {
		t.Fatalf("no reply to the numeric ID request: %v", fromConn.Err())
	}
	if got, want := fromConn.Text(), `{"jsonrpc":"2.0","id":7,"result":{"echo":"ok/number"}}`; got != want {
		t.Errorf("numeric ID reply = %s, want %s", got, want)
	}
	send(`{"jsonrpc":"2.0","method":"ok/notification"}`)
	deadline := time.Now().Add(exchangeTimeout)
	for {
		handler.mu.Lock()
		n := len(handler.notifications)
		handler.mu.Unlock()
		if n == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	handler.checkMalformed(t,
		"acp: request id has invalid type object",
		"acp: request id has invalid type array",
		"acp: request id has invalid type boolean",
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
	if !slices.Equal(requests, []string{"ok/string", "ok/number"}) {
		t.Errorf("requests = %q, want ok/string and ok/number", requests)
	}
}

func TestCallSentReportsAFinishedWrite(t *testing.T) {
	t.Parallel()
	agentOut, connIn := io.Pipe()
	t.Cleanup(func() { _ = agentOut.Close() })
	t.Cleanup(func() { _ = connIn.Close() })
	connOut, agentIn := io.Pipe()
	t.Cleanup(func() { _ = connOut.Close() })
	t.Cleanup(func() { _ = agentIn.Close() })
	conn := NewConn(agentOut, agentIn, &recordingHandler{})
	t.Cleanup(conn.Close)

	var writtenFlag atomic.Bool
	sent := make(chan struct{})
	returned := make(chan error, 1)
	var result PromptResponse
	go func() {
		returned <- conn.CallSent(t.Context(), MethodSessionPrompt, nil, &result, func(w bool) {
			writtenFlag.Store(w)
			close(sent)
		})
	}()
	request, err := bufio.NewReader(connOut).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("sent was not called after the write")
	}
	if !writtenFlag.Load() {
		t.Fatal("CallSent reported a finished write as not written")
	}
	var msg message
	if err := json.Unmarshal(request, &msg); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(connIn, `{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}`+"\n", msg.ID); err != nil {
		t.Fatal(err)
	}
	if err := <-returned; err != nil || result.StopReason != "end_turn" {
		t.Fatalf("CallSent() = %v, result = %+v", err, result)
	}
}

func TestCallSentReportsAFailedWrite(t *testing.T) {
	t.Parallel()
	agentOut, connIn := io.Pipe()
	t.Cleanup(func() { _ = agentOut.Close() })
	t.Cleanup(func() { _ = connIn.Close() })
	conn := NewConn(agentOut, failingWriter{}, &recordingHandler{})
	t.Cleanup(conn.Close)

	calls := 0
	written := true
	err := conn.CallSent(t.Context(), MethodSessionPrompt, nil, nil, func(w bool) { calls++; written = w })
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("CallSent() = %v, want ErrClosed", err)
	}
	if calls != 1 || written {
		t.Fatalf("sent ran %d times with written = %v, want once with false", calls, written)
	}
	// A call on the closed connection never reaches the agent either.
	calls, written = 0, true
	if err := conn.CallSent(t.Context(), MethodSessionPrompt, nil, nil, func(w bool) { calls++; written = w }); !errors.Is(err, ErrClosed) || calls != 1 || written {
		t.Fatalf("closed CallSent() = %v, calls %d, written %v", err, calls, written)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }
