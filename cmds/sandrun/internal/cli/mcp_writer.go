// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
	"sync"
)

// abandonableWriter writes frames on a dedicated goroutine so that the end of
// its context, or Close, can abandon a write that is blocked on a full pipe.
//
// A client may keep the read end of standard output open and stop reading it.
// A synchronous write then stays blocked in the kernel, and the MCP server
// cannot finish shutting down after the first interrupt because it waits for
// the in-flight response write, and the SDK closes the connection only after
// its in-flight requests finish. The end of the context that Run received (the
// interrupt) therefore releases the caller of the blocked Write, as does
// Close, with io.ErrClosedPipe; the goroutine stays blocked in the kernel
// until the process exits, which follows Run returning. Frames keep their
// order because the SDK serializes calls to Write, and a failed write is
// reported to the caller of that Write, as with a direct write.
type abandonableWriter struct {
	ctx       context.Context
	w         io.Writer
	requests  chan writeRequest
	closed    chan struct{}
	closeOnce sync.Once
	startOnce sync.Once
}

type writeRequest struct {
	data   []byte
	result chan writeResult
}

type writeResult struct {
	n   int
	err error
}

func newAbandonableWriter(ctx context.Context, w io.Writer) *abandonableWriter {
	return &abandonableWriter{
		ctx:      ctx,
		w:        w,
		requests: make(chan writeRequest),
		closed:   make(chan struct{}),
	}
}

func (a *abandonableWriter) loop() {
	for {
		select {
		case req := <-a.requests:
			n, err := a.w.Write(req.data)
			req.result <- writeResult{n, err}
		case <-a.closed:
			return
		case <-a.ctx.Done():
			return
		}
	}
}

// Write returns after the frame is written or the writer is closed.
func (a *abandonableWriter) Write(p []byte) (int, error) {
	select {
	case <-a.closed:
		return 0, io.ErrClosedPipe
	case <-a.ctx.Done():
		return 0, io.ErrClosedPipe
	default:
	}
	a.startOnce.Do(func() { go a.loop() })
	// The goroutine owns its copy: it can outlive an abandoned Write.
	req := writeRequest{data: append([]byte(nil), p...), result: make(chan writeResult, 1)}
	select {
	case a.requests <- req:
	case <-a.closed:
		return 0, io.ErrClosedPipe
	case <-a.ctx.Done():
		return 0, io.ErrClosedPipe
	}
	select {
	case res := <-req.result:
		return res.n, res.err
	case <-a.closed:
		return 0, io.ErrClosedPipe
	case <-a.ctx.Done():
		return 0, io.ErrClosedPipe
	}
}

// Close abandons a blocked write. It leaves the underlying writer open: the
// caller owns it.
func (a *abandonableWriter) Close() error {
	a.closeOnce.Do(func() { close(a.closed) })
	return nil
}
