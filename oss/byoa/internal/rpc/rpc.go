// SPDX-License-Identifier: Apache-2.0

// Package rpc is a client connection for JSON-RPC 2.0 with one message on each
// line of the stdio of an agent. Codex app-server and the Agent Client Protocol
// use this transport.
package rpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
)

// MaxMessageSize limits one message of an agent. A larger message closes the
// connection.
const MaxMessageSize = 64 << 20

// JSON-RPC error codes.
const (
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// ErrClosed is the result of a call on a closed connection.
var ErrClosed = errors.New("rpc: connection closed")

// Error is a JSON-RPC error object. Its message can hold data of the agent, so
// it never goes to a log or to a client.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("rpc: error %d", e.Code) }

// Handler receives the messages that the agent sends. The reader calls both
// methods in the order of the messages. A method must not wait for a reply of
// the agent, because the reader reads that reply later.
type Handler interface {
	Notify(method string, params json.RawMessage)
	// Request handles a request. The handler calls request.Reply or
	// request.Fail once, also later and on another goroutine.
	Request(request *Request)
}

// Request is a request of the agent.
type Request struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage

	conn *Conn
	once sync.Once
}

// Reply sends the result. Only the first Reply or Fail has an effect.
func (r *Request) Reply(result any) {
	r.once.Do(func() { r.conn.enqueue(message{ID: r.ID, Result: mustMarshal(result)}) })
}

// Fail sends an error.
func (r *Request) Fail(code int, text string) {
	r.once.Do(func() { r.conn.enqueue(message{ID: r.ID, Error: &Error{Code: code, Message: text}}) })
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

type outcome struct {
	result json.RawMessage
	err    error
}

type call struct {
	onResult func(json.RawMessage) error
	done     chan outcome
}

// Conn is one connection.
type Conn struct {
	handler Handler

	mu     sync.Mutex
	queue  [][]byte
	wake   chan struct{}
	nextID int64
	calls  map[string]*call
	closed bool
	done   chan struct{}
}

// New starts a connection. It closes at the end of r or after a failed write.
func New(r io.Reader, w io.Writer, handler Handler) *Conn {
	c := &Conn{handler: handler, wake: make(chan struct{}, 1), calls: map[string]*call{}, done: make(chan struct{})}
	go c.read(r)
	go c.write(w)
	return c
}

// Done is closed when the connection ended.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Call sends a request and decodes the result into result, which can be nil.
// When ctx ends before the reply, Call returns the error of ctx.
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	return c.CallThen(ctx, method, params, func(raw json.RawMessage) error {
		if result == nil {
			return nil
		}
		return json.Unmarshal(raw, result)
	})
}

// CallThen is Call with a function that receives the result on the reader
// goroutine, before the reader handles the next message. A caller uses it to
// register a session before the first event of the session.
func (c *Conn) CallThen(ctx context.Context, method string, params any, onResult func(json.RawMessage) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	pending := &call{onResult: onResult, done: make(chan outcome, 1)}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	c.nextID++
	id := strconv.FormatInt(c.nextID, 10)
	c.calls[id] = pending
	c.enqueueLocked(message{ID: json.RawMessage(id), Method: method, Params: raw})
	c.mu.Unlock()
	select {
	case got := <-pending.done:
		return got.err
	case <-ctx.Done():
		c.mu.Lock()
		if _, open := c.calls[id]; open {
			// The entry stays without its function until the late reply.
			pending.onResult = nil
			c.mu.Unlock()
			return ctx.Err()
		}
		c.mu.Unlock()
		// The reader handles the reply now. Wait for it, so that onResult never
		// runs after CallThen returned.
		return (<-pending.done).err
	}
}

// Notify sends a notification.
func (c *Conn) Notify(method string, params any) {
	c.enqueue(message{Method: method, Params: mustMarshal(params)})
}

func (c *Conn) enqueue(m message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.enqueueLocked(m)
}

// enqueueLocked adds a message for the writer. The queue has no limit, because
// an agent that stops reading must not block the reader. Its length is limited
// by the number of open requests.
func (c *Conn) enqueueLocked(m message) {
	if c.closed {
		return
	}
	m.JSONRPC = "2.0"
	c.queue = append(c.queue, append(mustMarshal(m), '\n'))
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *Conn) write(w io.Writer) {
	for {
		c.mu.Lock()
		queue := c.queue
		c.queue = nil
		c.mu.Unlock()
		for _, line := range queue {
			if _, err := w.Write(line); err != nil {
				c.close()
				return
			}
		}
		if len(queue) > 0 {
			continue
		}
		select {
		case <-c.wake:
		case <-c.done:
			return
		}
	}
}

func (c *Conn) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	for _, pending := range c.calls {
		pending.done <- outcome{err: ErrClosed}
	}
	c.calls = nil
	close(c.done)
}

func (c *Conn) read(r io.Reader) {
	defer c.close()
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64<<10), MaxMessageSize)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var m message
		// A line that is not a message, for example a warning of the runtime,
		// is ignored.
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		c.dispatch(m)
	}
}

func (c *Conn) dispatch(m message) {
	hasID := len(m.ID) > 0 && string(m.ID) != "null"
	switch {
	case m.Method != "" && hasID:
		c.handler.Request(&Request{ID: m.ID, Method: m.Method, Params: m.Params, conn: c})
	case m.Method != "":
		c.handler.Notify(m.Method, m.Params)
	case hasID:
		c.resolve(m)
	}
}

func (c *Conn) resolve(m message) {
	id := string(m.ID)
	if text, err := strconv.Unquote(id); err == nil {
		id = text
	}
	c.mu.Lock()
	pending := c.calls[id]
	delete(c.calls, id)
	var onResult func(json.RawMessage) error
	if pending != nil {
		onResult = pending.onResult
	}
	c.mu.Unlock()
	if pending == nil {
		return
	}
	got := outcome{result: m.Result}
	switch {
	case m.Error != nil:
		got.err = m.Error
	case onResult != nil:
		got.err = onResult(m.Result)
	}
	pending.done <- got
}

func mustMarshal(value any) json.RawMessage {
	raw, err := json.Marshal(value)
	if err != nil {
		// The callers pass only types of BYOA, which always encode.
		panic(fmt.Sprintf("rpc: encode %T: %v", value, err))
	}
	return raw
}
