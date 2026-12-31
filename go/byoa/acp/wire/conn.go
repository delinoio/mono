// SPDX-License-Identifier: Apache-2.0

// Package wire is the client side of the Agent Client Protocol (ACP): a
// JSON-RPC 2.0 connection over newline-delimited JSON on the stdio of the
// agent process, and the ACP messages for a session. See
// https://agentclientprotocol.com/protocol/schema.
package wire

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"sync"
)

// maxMessageSize limits one JSON-RPC message from the agent. Tool output
// and file contents can make single updates large.
const maxMessageSize = 64 << 20

// maxAbandonedRequests bounds the FIFO of locally canceled calls that can
// still receive a reply. A reply to an evicted ID is reported as unknown.
const maxAbandonedRequests = 256

// JSON-RPC error codes.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// RPCError is a JSON-RPC error object.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("acp: JSON-RPC error %d: %s", e.Code, e.Message)
}

// ReportedError is a protocol failure of a reply that the connection already
// passed to Handler.HandleMalformed. A call returns it so that its caller does
// not report the same failure a second time.
type ReportedError struct{ Err error }

func (e *ReportedError) Error() string { return e.Err.Error() }

func (e *ReportedError) Unwrap() error { return e.Err }

// ErrClosed is returned by calls when the connection is closed.
var ErrClosed = errors.New("acp: connection closed")

// Sequence identifies a message's position in this connection's input stream.
type Sequence uint64

// Handler receives the messages that the agent sends to the client.
type Handler interface {
	// HandleNotification is called on the reader goroutine, in message
	// order. It must not block for long.
	HandleNotification(method string, params json.RawMessage, sequence Sequence)
	// HandleRequest is called on its own goroutine. It returns the result
	// or an error; an *RPCError is sent unchanged.
	HandleRequest(ctx context.Context, method string, params json.RawMessage) (any, error)
	// HandleMalformed is called for a message that is not valid JSON-RPC.
	// The connection continues.
	HandleMalformed(err error)
}

// RequestAdmitter is an optional extension of Handler. AdmitRequest runs on
// the reader goroutine, in message order, after the connection accepts an
// incoming request and before the goroutine of HandleRequest starts. The
// context it returns is the one HandleRequest receives, so a handler can bind
// the request to the state that was current when the agent sent it. Every
// response that the agent wrote earlier is already handled at that point, and
// no later response is. AdmitRequest must not block for long.
type RequestAdmitter interface {
	AdmitRequest(ctx context.Context, method string) context.Context
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
}

type incomingMessage struct {
	message
	Error json.RawMessage `json:"error"`
}

type outgoingReply struct {
	message
	Error *RPCError `json:"error,omitempty"`
}

type response struct {
	result   json.RawMessage
	err      error
	sequence Sequence
	// closed marks the response that closeCalls makes up for a call that
	// the connection ended. It is not a reply of the agent.
	closed bool
}

func (r response) decode(ctx context.Context, method string, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.err != nil {
		return r.err
	}
	if result != nil {
		if err := json.Unmarshal(r.result, result); err != nil {
			return fmt.Errorf("acp: decode %s result: %w", method, err)
		}
	}
	return nil
}

// outgoing is one message for the writer goroutine.
type outgoing struct {
	ctx       context.Context
	data      []byte
	admission chan error
	written   chan struct{}
}

// Conn is one JSON-RPC connection.
type Conn struct {
	w       io.Writer
	handler Handler

	// out passes messages to the writer goroutine. A write to an agent
	// that stops reading blocks in the pipe; only the writer goroutine
	// waits there. Senders stop waiting when their context ends or the
	// connection closes.
	out chan outgoing

	mu        sync.Mutex
	nextID    int64
	pending   map[string]chan response
	abandoned []string // oldest first, protected by mu
	closed    bool
	done      chan struct{}
	err       error

	ctx      context.Context
	cancel   context.CancelFunc
	readDone chan struct{}
	requests sync.WaitGroup // only the reader starts requests
	drained  chan struct{}
}

// NewConn starts reading r and returns the connection. Calls stop on
// Close, at the end of r, or after a write fails.
func NewConn(r io.Reader, w io.Writer, handler Handler) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Conn{
		w:        w,
		handler:  handler,
		out:      make(chan outgoing),
		pending:  make(map[string]chan response),
		done:     make(chan struct{}),
		readDone: make(chan struct{}),
		drained:  make(chan struct{}),
		ctx:      ctx,
		cancel:   cancel,
	}
	go c.read(r)
	go c.write()
	return c
}

// Done is closed when the reader ends or a write fails.
func (c *Conn) Done() <-chan struct{} { return c.done }

// ReadDone is closed when the reader ends, even if a write failed earlier.
func (c *Conn) ReadDone() <-chan struct{} { return c.readDone }

// Drained is closed after the reader and all accepted request handlers end.
func (c *Conn) Drained() <-chan struct{} { return c.drained }

// Err returns the first terminal read or write error, or nil.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Call sends a request and waits for its response. When ctx ends first,
// even while the request waits to be written, Call returns the context
// error. It ignores the first valid late reply to a retained ID that was
// accepted by the writer.
func (c *Conn) Call(ctx context.Context, method string, params any, result any) error {
	return c.CallSent(ctx, method, params, result, nil)
}

// CallSent is Call with a callback. It calls sent once after it stops
// waiting for the write, before waiting for the response or returning a
// send error. The writer keeps accepted messages in order. The argument of
// sent is true only when the request is known to have reached the agent: the
// writer finished it, or the agent already replied to it. It is false when the
// write failed or never started, and when the connection closed before the
// write was known to be finished; the request may still have been written
// then.
func (c *Conn) CallSent(ctx context.Context, method string, params any, result any, sent func(written bool)) error {
	_, err := c.call(ctx, method, params, result, sent)
	return err
}

// CallWithSequence is Call with the position of the reply in the input stream.
func (c *Conn) CallWithSequence(ctx context.Context, method string, params any, result any) (Sequence, error) {
	return c.call(ctx, method, params, result, nil)
}

func (c *Conn) call(ctx context.Context, method string, params any, result any, sent func(written bool)) (Sequence, error) {
	var once sync.Once
	markSent := func(written bool) {
		if sent != nil {
			once.Do(func() { sent(written) })
		}
	}
	defer markSent(false)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, ErrClosed
	}
	c.nextID++
	id := strconv.FormatInt(c.nextID, 10)
	ch := make(chan response, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	raw, err := json.Marshal(params)
	if err != nil {
		c.forget(id, false)
		return 0, err
	}
	admitted, written, err := c.send(ctx, message{JSONRPC: "2.0", ID: json.RawMessage(id), Method: method, Params: raw})
	if err != nil {
		c.forget(id, admitted && err == ctx.Err())
		if errors.Is(err, ErrClosed) {
			// The reader can receive a reply and reach EOF before the
			// caller observes that the writer finished.
			select {
			case resp := <-ch:
				// A reply of the agent proves that it received the
				// request. The response that closeCalls makes up does not.
				markSent(written || !resp.closed)
				return resp.sequence, resp.decode(ctx, method, result)
			default:
			}
		}
		markSent(written)
		return 0, err
	}
	markSent(true)
	select {
	case <-ctx.Done():
		c.forget(id, true)
		return 0, ctx.Err()
	case resp := <-ch:
		return resp.sequence, resp.decode(ctx, method, result)
	case <-c.ctx.Done():
		// The reader removes the call from the pending set before it reports
		// a malformed reply, so closeCalls cannot signal ch while the
		// handler runs. Observe the closure here, and prefer a reply that is
		// already available.
		select {
		case resp := <-ch:
			return resp.sequence, resp.decode(ctx, method, result)
		default:
		}
		c.forget(id, false)
		return 0, ErrClosed
	}
}

// Notify sends a notification. It returns the context error when ctx ends
// before the notification is written.
func (c *Conn) Notify(ctx context.Context, method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	_, _, err = c.send(ctx, message{JSONRPC: "2.0", Method: method, Params: raw})
	return err
}

// Close stops request handlers, the writer goroutine and pending calls.
// It does not close the reader or the writer; the owner of the process
// does. A write that is blocked in w ends when the owner closes w.
func (c *Conn) Close() {
	c.closeCalls(nil)
}

func (c *Conn) forget(id string, abandon bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, pending := c.pending[id]; abandon && pending {
		if len(c.abandoned) == maxAbandonedRequests {
			c.abandoned = slices.Delete(c.abandoned, 0, 1)
		}
		c.abandoned = append(c.abandoned, id)
	}
	delete(c.pending, id)
}

// send queues m for the writer and waits until it is written. admitted is true
// when the writer accepted m. written is true only when the writer finished
// the write of m. After an error with admitted and not written, m may or may
// not have reached the agent. It returns when ctx ends or the connection
// closes before the write ends. The writer admits no message after ctx ended
// or the connection closed.
func (c *Conn) send(ctx context.Context, m any) (admitted, written bool, err error) {
	data, err := json.Marshal(m)
	if err != nil {
		return false, false, err
	}
	if err := ctx.Err(); err != nil {
		return false, false, err
	}
	req := outgoing{
		ctx:       ctx,
		data:      append(data, '\n'),
		admission: make(chan error, 1),
		written:   make(chan struct{}),
	}
	select {
	case c.out <- req:
	case <-ctx.Done():
		return false, false, ctx.Err()
	case <-c.ctx.Done():
		return false, false, ErrClosed
	}
	// The writer reports admission before it can block in Write.
	if err := <-req.admission; err != nil {
		return false, false, err
	}
	// finished reports a write that completed before the select noticed it.
	finished := func() bool {
		select {
		case <-req.written:
			return true
		default:
			return false
		}
	}
	select {
	case <-req.written:
		return true, true, nil
	case <-ctx.Done():
		return true, finished(), ctx.Err()
	case <-c.ctx.Done():
		return true, finished(), ErrClosed
	}
}

// write writes the messages of send in order until the connection closes.
func (c *Conn) write() {
	for {
		select {
		case req := <-c.out:
			admitErr := c.admit(req.ctx)
			req.admission <- admitErr
			if admitErr != nil {
				continue
			}
			n, err := c.w.Write(req.data)
			if err == nil && n != len(req.data) {
				err = io.ErrShortWrite
			}
			if err != nil {
				c.closeCalls(fmt.Errorf("acp: write: %w", err))
				return
			}
			close(req.written)
		case <-c.ctx.Done():
			return
		}
	}
}

// admit decides whether the writer starts the write of a message. The
// connection can close after send queued the message and before the writer
// takes it, so the context of the caller is not enough. A write that was
// admitted before the closure can still finish.
func (c *Conn) admit(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	return nil
}

// closeCalls releases callers as ErrClosed. The transport error goes to
// the connection owner through Done and Err, which report one failure.
func (c *Conn) closeCalls(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return
	}
	c.err = err
	c.closed = true
	for _, ch := range c.pending {
		ch <- response{err: ErrClosed, closed: true}
	}
	c.pending = nil
	c.abandoned = nil
	c.cancel()
	if err != nil {
		close(c.done)
	}
}

func (c *Conn) read(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64<<10), maxMessageSize)
	var sequence Sequence
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		sequence++
		c.dispatch(append([]byte(nil), line...), sequence)
	}
	err := scanner.Err()
	if err == nil {
		err = io.EOF
	}
	c.closeCalls(err)
	close(c.readDone)
	c.requests.Wait()
	close(c.drained)
}

func (c *Conn) dispatch(line []byte, sequence Sequence) {
	var m incomingMessage
	if err := json.Unmarshal(line, &m); err != nil {
		c.handler.HandleMalformed(fmt.Errorf("acp: parse message: %w", err))
		return
	}
	// A method message with an ID member is a request, also when the ID is
	// null; only a message without the member is a notification. hasID is
	// narrower: a null ID never names a call of this connection.
	isRequest := m.Method != "" && len(m.ID) > 0
	hasID := len(m.ID) > 0 && string(m.ID) != "null"
	if m.JSONRPC != "2.0" {
		versionErr := errors.New("acp: message without jsonrpc 2.0")
		// A reply with a bad version still fails its matching call so the
		// caller does not wait for another reply. A malformed request or
		// notification only reports the version error.
		if m.Method == "" && hasID {
			c.resolve(m, sequence, versionErr)
		} else {
			c.handler.HandleMalformed(versionErr)
		}
		return
	}
	if isRequest && !validRequestID(m.ID) {
		// JSON-RPC allows only string, number and null IDs. Reject the
		// message without running a handler so the reply cannot echo an
		// object, array or boolean ID.
		c.handler.HandleMalformed(fmt.Errorf("acp: request id has invalid type %s", jsonTypeName(m.ID)))
		return
	}
	if m.Method != "" && (len(m.Result) > 0 || len(m.Error) > 0) {
		// A request or notification must not carry a response outcome. Reject
		// the envelope without running any handler. When its ID names an
		// outstanding call, fail that call too so it does not wait for a reply
		// that will not come.
		mixedErr := errors.New("acp: message with both method and response outcome")
		if hasID {
			c.resolve(m, sequence, mixedErr)
		} else {
			c.handler.HandleMalformed(mixedErr)
		}
		return
	}
	switch {
	case isRequest:
		ctx := c.ctx
		if admitter, ok := c.handler.(RequestAdmitter); ok {
			ctx = admitter.AdmitRequest(ctx, m.Method)
		}
		c.requests.Go(func() { c.serve(ctx, m.message) })
	case m.Method != "":
		c.handler.HandleNotification(m.Method, m.Params, sequence)
	case hasID:
		c.resolve(m, sequence, nil)
	default:
		c.handler.HandleMalformed(errors.New("acp: message without method or id"))
	}
}

// validRequestID reports whether a present raw ID is a JSON string, number or
// null.
func validRequestID(id json.RawMessage) bool {
	if string(id) == "null" {
		return true
	}
	switch first := bytes.TrimSpace(id)[0]; {
	case first == '"', first == '-', first >= '0' && first <= '9':
		return true
	}
	return false
}

// jsonTypeName names the JSON type of a raw value for diagnostics.
func jsonTypeName(raw json.RawMessage) string {
	switch bytes.TrimSpace(raw)[0] {
	case '{':
		return "object"
	case '[':
		return "array"
	case 't', 'f':
		return "boolean"
	default:
		return "unknown"
	}
}

// resolve completes the call named by the message ID. A non-nil forcedErr is a
// protocol error that replaces the outcome the message carries.
func (c *Conn) resolve(m incomingMessage, sequence Sequence, forcedErr error) {
	id := string(m.ID)
	// The bridge sends numeric IDs; accept an agent that echoes them as
	// strings.
	if unquoted, err := strconv.Unquote(id); err == nil {
		id = unquoted
	}
	reply, protocolErr := response{}, forcedErr
	if protocolErr == nil {
		reply, protocolErr = m.outcome(id)
	}
	c.mu.Lock()
	if c.err != nil {
		// The transport has released all reply waiters. Buffered
		// responses can still arrive while the reader drains.
		c.mu.Unlock()
		return
	}
	ch := c.pending[id]
	known := ch != nil
	if known {
		delete(c.pending, id)
	} else if i := slices.Index(c.abandoned, id); i >= 0 {
		known = true
		if protocolErr == nil {
			c.abandoned = slices.Delete(c.abandoned, i, i+1)
		}
	}
	c.mu.Unlock()
	if protocolErr != nil {
		c.handler.HandleMalformed(protocolErr)
		reply.err = &ReportedError{Err: protocolErr}
	} else if !known {
		c.handler.HandleMalformed(fmt.Errorf("acp: response to unknown request %s", id))
	}
	if ch != nil {
		reply.sequence = sequence
		ch <- reply
	}
}

func (m incomingMessage) outcome(id string) (response, error) {
	switch {
	case len(m.Result) > 0 && len(m.Error) > 0:
		return response{}, fmt.Errorf("acp: response to request %s with both result and error", id)
	case len(m.Result) > 0:
		return response{result: m.Result}, nil
	case len(m.Error) == 0:
		return response{}, fmt.Errorf("acp: response to request %s without result or error", id)
	}
	var fields struct {
		Code    *int            `json:"code"`
		Message *string         `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(m.Error, &fields); err != nil {
		return response{}, fmt.Errorf("acp: parse message: %w", err)
	}
	if fields.Code == nil || fields.Message == nil {
		return response{}, fmt.Errorf("acp: response to request %s with invalid error object", id)
	}
	return response{err: &RPCError{Code: *fields.Code, Message: *fields.Message, Data: fields.Data}}, nil
}

func (c *Conn) serve(ctx context.Context, m message) {
	result, err := c.handler.HandleRequest(ctx, m.Method, m.Params)
	reply := outgoingReply{message: message{JSONRPC: "2.0", ID: m.ID}}
	if err != nil {
		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) {
			rpcErr = &RPCError{Code: CodeInternalError, Message: err.Error()}
		}
		reply.Error = rpcErr
	} else {
		raw, merr := json.Marshal(result)
		if merr != nil {
			reply.Error = &RPCError{Code: CodeInternalError, Message: "encode result"}
		} else {
			reply.Result = raw
		}
	}
	_, _, _ = c.send(c.ctx, reply)
}
