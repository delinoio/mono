// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"

	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// ErrConnectionClosed reports a call on a connection whose process ended.
var ErrConnectionClosed = errors.New("the agent connection is closed")

// RPCError is an error reply of an agent.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error leaves out the message, because an agent can put prompts, paths and
// account names in it.
func (e *RPCError) Error() string { return fmt.Sprintf("the agent replied with error %d", e.Code) }

// JSON-RPC error codes.
const (
	RPCInvalidRequest = -32600
	RPCMethodNotFound = -32601
	RPCInvalidParams  = -32602
	RPCInternalError  = -32603
)

// Incoming is a notification or a request of an agent.
type Incoming struct {
	// ID is nil for a notification.
	ID     json.RawMessage
	Method string
	Params json.RawMessage
}

type wireMessage struct {
	Version string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// wireResult is a successful reply. JSON-RPC requires the result also when it
// is null.
type wireResult struct {
	Version string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

type wireInput struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *RPCError       `json:"error"`
}

type reply struct {
	result json.RawMessage
	err    error
}

// Conn is a JSON-RPC connection to an agent process.
type Conn struct {
	*Process
	version string
	handle  func(Incoming)

	mu      sync.Mutex
	next    int64
	pending map[string]chan reply
	closed  chan struct{}
	// outgoing has the lines that wait for write, and wake reports a new one.
	outgoing [][]byte
	wake     chan struct{}
}

// NewConn starts reading from the process. handle gets each notification and
// request in the order of the agent, and a reply is delivered only after all
// messages before it were handled. handle must not wait for a reply.
// version is the value of the `jsonrpc` field. Codex does not use the field.
func NewConn(process *Process, version string, handle func(Incoming)) *Conn {
	c := &Conn{
		Process: process, version: version, handle: handle,
		pending: map[string]chan reply{}, closed: make(chan struct{}), wake: make(chan struct{}, 1),
	}
	go c.read()
	go c.write()
	return c
}

func (c *Conn) read() {
	defer func() {
		c.mu.Lock()
		close(c.closed)
		c.mu.Unlock()
	}()
	for {
		line, err := c.ReadLine()
		if err != nil {
			// The agent closed its output, so it cannot do more work.
			if errors.Is(err, errLineTooLong) {
				c.log.Error("agent_line_too_long")
				go c.Kill(StopBadOutput)
			}
			return
		}
		var message wireInput
		if err := json.Unmarshal(line, &message); err != nil {
			// Some programs print a notice before their first message.
			c.log.Warn("agent_line_ignored", "bytes", len(line))
			continue
		}
		if message.Method != "" {
			if bytes.Equal(message.ID, []byte("null")) {
				message.ID = nil
			}
			c.handle(Incoming{ID: message.ID, Method: message.Method, Params: message.Params})
			continue
		}
		c.mu.Lock()
		waiting := c.pending[string(message.ID)]
		delete(c.pending, string(message.ID))
		c.mu.Unlock()
		if waiting == nil {
			continue
		}
		if message.Error != nil {
			waiting <- reply{err: message.Error}
		} else {
			waiting <- reply{result: message.Result}
		}
	}
}

// WriteJSON sends one line after all earlier ones. It does not wait for the
// agent, so that an agent that does not read its input cannot delay the end of
// a context. It hides Process.WriteJSON.
func (c *Conn) WriteJSON(value any) error {
	line, err := json.Marshal(value)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if isClosed(c.closed) {
		return ErrConnectionClosed
	}
	c.outgoing = append(c.outgoing, line)
	select {
	case c.wake <- struct{}{}:
	default:
	}
	return nil
}

func (c *Conn) write() {
	for {
		select {
		case <-c.wake:
		case <-c.closed:
			return
		}
		c.mu.Lock()
		lines := c.outgoing
		c.outgoing = nil
		c.mu.Unlock()
		for _, line := range lines {
			if err := c.writeLine(line); err != nil {
				// A part of the line can be written, so the agent cannot read the
				// next one. Stop closes the input itself.
				if !errors.Is(err, os.ErrClosed) {
					c.log.Error("agent_input_failed")
					c.Kill(StopInputBlocked)
				}
				return
			}
		}
	}
}

// Closed is closed when no more messages arrive.
func (c *Conn) Closed() <-chan struct{} { return c.closed }

// Call sends a request and decodes its result into result, unless result is
// nil. When ctx ends first, a late reply is ignored.
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	return c.Send(method, params)(ctx, result)
}

// Send sends a request and returns a function that waits for the reply. The
// caller must call the function once. A message that the caller sends after
// Send arrives after the request.
func (c *Conn) Send(method string, params any) func(ctx context.Context, result any) error {
	waiting := make(chan reply, 1)
	c.mu.Lock()
	c.next++
	id := strconv.FormatInt(c.next, 10)
	c.pending[id] = waiting
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}
	if err := c.WriteJSON(wireMessage{Version: c.version, ID: json.RawMessage(id), Method: method, Params: params}); err != nil {
		forget()
		return func(context.Context, any) error { return ErrConnectionClosed }
	}
	return func(ctx context.Context, result any) error { return c.receive(ctx, method, waiting, forget, result) }
}

func (c *Conn) receive(ctx context.Context, method string, waiting <-chan reply, forget func(), result any) error {
	var received reply
	select {
	case received = <-waiting:
	case <-ctx.Done():
		forget()
		return ctx.Err()
	case <-c.closed:
		// The reader delivered a reply before it closed the channel.
		select {
		case received = <-waiting:
		default:
			return ErrConnectionClosed
		}
	}
	if received.err != nil {
		return received.err
	}
	if result == nil {
		return nil
	}
	if err := json.Unmarshal(received.result, result); err != nil {
		return Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "the agent sent a malformed reply to %s", method)
	}
	return nil
}

// Notify sends a notification.
func (c *Conn) Notify(method string, params any) error {
	return c.WriteJSON(wireMessage{Version: c.version, Method: method, Params: params})
}

// Reply answers a request. A failed write is not an error, because the end of
// the connection is reported to the waiting run.
func (c *Conn) Reply(id json.RawMessage, result any) {
	_ = c.WriteJSON(wireResult{Version: c.version, ID: id, Result: result})
}

// ReplyError rejects a request.
func (c *Conn) ReplyError(id json.RawMessage, code int, message string) {
	_ = c.WriteJSON(wireMessage{Version: c.version, ID: id, Error: &RPCError{Code: code, Message: message}})
}

// Failure converts an error of Call to an Error. An error that already has a
// code and the end of a context stay unchanged.
func Failure(method string, err error) error {
	var known *Error
	var rejected *RPCError
	switch {
	case err == nil, errors.As(err, &known), errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "the agent did not answer %s in time", method)
	case errors.As(err, &rejected):
		return Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "the agent rejected %s with error %d", method, rejected.Code)
	default:
		return Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "the agent process ended during %s", method)
	}
}
