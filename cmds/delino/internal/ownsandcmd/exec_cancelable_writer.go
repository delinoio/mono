// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"time"
)

// errOutputAbandoned reports that a write of a sandbox exec stream was still
// blocked when the command context ended.
var errOutputAbandoned = errors.New("output write abandoned after interrupt")

// outputAbandonGrace is how long a write that is still running when the
// context ends may finish before it is abandoned. A write that completes or
// fails together with the interrupt keeps its own outcome, so a definite write
// error is not reported as an interrupt, while a write blocked on a full pipe
// is given up after a short delay.
const outputAbandonGrace = 100 * time.Millisecond

// cancelableWriter writes to w but stops waiting when ctx ends. A write to a
// full pipe blocks in the kernel until a reader drains it and a context cannot
// interrupt it, so without this the first interrupt could not reach the exit
// handling of sandbox exec while the consumer of standard output is stalled.
//
// The abandoned write keeps running in its own goroutine until the process
// exits, and its outcome is unknown. Every later write fails immediately with
// errOutputAbandoned, so no later data can interleave with the unfinished one.
// The abandoned write reads a private copy of the input, so the caller may reuse
// its buffer as soon as Write returns, as io.Writer allows.
// The writer is safe for concurrent use and runs one write at a time:
// sandbox exec shares its standard error writer with the log handler, whose
// records the SDK can write from its own goroutines. The end of ctx bounds the
// write in progress and therefore also the wait of the other callers.
type cancelableWriter struct {
	ctx       context.Context
	w         io.Writer
	mu        sync.Mutex
	abandoned bool
}

// isAbandoned reports whether the writer gave up a blocked write.
func (c *cancelableWriter) isAbandoned() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.abandoned
}

func (c *cancelableWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.abandoned {
		return 0, errOutputAbandoned
	}
	type result struct {
		n   int
		err error
	}
	done := make(chan result, 1)
	// The goroutine can outlive this call, so it must not retain p.
	buf := bytes.Clone(p)
	go func() {
		n, err := c.w.Write(buf)
		done <- result{n, err}
	}()
	select {
	case r := <-done:
		return r.n, r.err
	case <-c.ctx.Done():
	}
	grace := time.NewTimer(outputAbandonGrace)
	defer grace.Stop()
	select {
	case r := <-done:
		return r.n, r.err
	case <-grace.C:
	}
	c.abandoned = true
	return 0, errOutputAbandoned
}
