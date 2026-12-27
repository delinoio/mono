// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// inputEndStallGrace is how long a response write may make no progress
	// after the MCP input ended before the writer abandons it. A client that
	// sent its requests and closed standard input, but still reads the
	// responses, keeps making progress and is unaffected.
	inputEndStallGrace = 2 * time.Second
	// writeChunkSize bounds one write to the underlying writer. A blocked
	// write reports nothing until it returns, so the writer observes progress
	// only between these writes: a reader that keeps draining a large frame
	// must make room for one chunk within the grace period. A larger chunk
	// abandons readers that are still reading. A smaller one gains nothing on
	// Linux, whose full pipe makes room one 4 KiB page at a time.
	writeChunkSize = 4 << 10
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
// until the process exits, which follows Run returning. If the pipe drains
// before that, the blocked write completes and the goroutine starts no further
// chunk of the abandoned frame. Frames keep their order because the SDK
// serializes calls to Write, and a failed write is reported to the caller of
// that Write, as with a direct write.
//
// The end of the MCP input (InputEnded) does not release a write by itself,
// because the SDK finishes in-flight replies after input EOF and a one-shot
// client may still read them. It starts a stall check instead: a write that
// makes no progress for the grace period after the input ended is abandoned
// as if the writer were closed, so a client that closed its input and stopped
// reading its output cannot keep the server running.
type abandonableWriter struct {
	ctx       context.Context
	w         io.Writer
	requests  chan writeRequest
	closed    chan struct{}
	closeOnce sync.Once
	startOnce sync.Once

	inputEnded     chan struct{}
	inputEndedOnce sync.Once
	// grace is the stall time after the input ended that abandons a write.
	grace time.Duration
	// progress is when a write last started or completed a chunk. It keeps
	// the monotonic clock reading of time.Now, so that a system clock change
	// does not change the measured stall interval.
	progress atomic.Pointer[time.Time]
}

// errStalledWrite is the error of the write that was abandoned because it made
// no progress after the input ended.
var errStalledWrite = fmt.Errorf("response write stalled after the input ended: %w", io.ErrClosedPipe)

type writeRequest struct {
	data   []byte
	result chan writeResult
	// written counts the bytes of data that completed underlying writes
	// accepted, for a caller that abandons the request.
	written *atomic.Int64
}

// abandon returns the result of a Write whose request is abandoned.
func (r writeRequest) abandon() (int, error) {
	return int(r.written.Load()), io.ErrClosedPipe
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

		inputEnded: make(chan struct{}),
		grace:      inputEndStallGrace,
	}
}

// InputEnded tells the writer that the MCP input reached EOF or failed. A
// write that then stalls is abandoned after the grace period.
func (a *abandonableWriter) InputEnded() {
	a.inputEndedOnce.Do(func() { close(a.inputEnded) })
}

func (a *abandonableWriter) markProgress() {
	now := time.Now()
	a.progress.Store(&now)
}

// lastProgress returns the time of the last markProgress call.
func (a *abandonableWriter) lastProgress() time.Time { return *a.progress.Load() }

// abandoned reports whether Close or the end of the context abandoned the
// writer. Both are permanent.
func (a *abandonableWriter) abandoned() bool {
	select {
	case <-a.closed:
		return true
	case <-a.ctx.Done():
		return true
	default:
		return false
	}
}

// writeChunks writes the data of req in bounded chunks and records progress
// after each. It starts no chunk after the writer is abandoned: the caller of
// Write has been released by then, and only a chunk that is already being
// written can still reach the client.
func (a *abandonableWriter) writeChunks(req writeRequest) (int, error) {
	data := req.data
	if len(data) == 0 {
		return a.w.Write(data)
	}
	written := 0
	for written < len(data) {
		if a.abandoned() {
			return written, io.ErrClosedPipe
		}
		chunk := data[written:min(written+writeChunkSize, len(data))]
		n, err := a.w.Write(chunk)
		written += n
		req.written.Store(int64(written))
		a.markProgress()
		if err != nil {
			return written, err
		}
		if n < len(chunk) {
			return written, io.ErrShortWrite
		}
	}
	return written, nil
}

func (a *abandonableWriter) loop() {
	for {
		select {
		case req := <-a.requests:
			n, err := a.writeChunks(req)
			req.result <- writeResult{n, err}
		case <-a.closed:
			return
		case <-a.ctx.Done():
			return
		}
	}
}

// Write returns after the frame is written or the writer is closed. When it
// abandons the frame, the count covers the completed underlying writes only.
func (a *abandonableWriter) Write(p []byte) (int, error) {
	if a.abandoned() {
		return 0, io.ErrClosedPipe
	}
	a.startOnce.Do(func() { go a.loop() })
	// The goroutine owns its copy: it can outlive an abandoned Write.
	req := writeRequest{
		data:    append([]byte(nil), p...),
		result:  make(chan writeResult, 1),
		written: new(atomic.Int64),
	}
	a.markProgress()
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
		return req.abandon()
	case <-a.ctx.Done():
		return req.abandon()
	case <-a.inputEnded:
	}
	return a.awaitAfterInputEnd(req)
}

// awaitAfterInputEnd waits for a write that is in flight when the input ends,
// and abandons it when it makes no progress for the grace period.
func (a *abandonableWriter) awaitAfterInputEnd(req writeRequest) (int, error) {
	timer := time.NewTimer(a.grace)
	defer timer.Stop()
	for {
		select {
		case res := <-req.result:
			return res.n, res.err
		case <-a.closed:
			return req.abandon()
		case <-a.ctx.Done():
			return req.abandon()
		case <-timer.C:
			idle := time.Since(a.lastProgress())
			if idle >= a.grace {
				// Fail the later frames at once instead of stalling again.
				_ = a.Close()
				n, _ := req.abandon()
				return n, errStalledWrite
			}
			timer.Reset(a.grace - idle)
		}
	}
}

// Close abandons a blocked write. It leaves the underlying writer open: the
// caller owns it.
func (a *abandonableWriter) Close() error {
	a.closeOnce.Do(func() { close(a.closed) })
	return nil
}
