// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"io"
	"os"
	"sync"
	"time"
)

const (
	// stderrQueueSize is the number of records that can wait for stderr.
	stderrQueueSize = 1024
	// stderrFlushTimeout bounds the wait of Close for the queued records:
	// enough for a reader that is alive to take them, short enough to keep the
	// exit prompt when nobody reads stderr.
	stderrFlushTimeout = 500 * time.Millisecond
)

// stderrQueue writes stderr diagnostics on its own goroutine. A stderr pipe
// that is full and unread blocks a write without bound, and no context ends
// that write. So no caller writes stderr itself: Write only queues a copy of
// the record, and the one goroutine writes the records in order.
//
// Drop policy: while the queue is full, Write drops the new record, and after a
// bounded flush Close leaves the unwritten records behind. stderr is a copy for
// a live reader; bridge.log and events.jsonl do not depend on it and lose
// nothing.
type stderrQueue struct {
	records chan []byte
	done    chan struct{}

	mu     sync.Mutex // guards closed and the close of records
	closed bool
}

func newStderrQueue(out io.Writer, size int) *stderrQueue {
	q := &stderrQueue{records: make(chan []byte, size), done: make(chan struct{})}
	go func() {
		defer close(q.done)
		for record := range q.records {
			// A write error, for example a closed reader, loses only this
			// record. There is no other place to report it.
			_, _ = out.Write(record)
		}
	}()
	return q
}

// Write queues a copy of p, because the caller reuses the buffer. It never
// blocks and reports a dropped record as written, so a slow stderr reader
// changes nothing for the caller.
func (q *stderrQueue) Write(p []byte) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return 0, os.ErrClosed
	}
	select {
	case q.records <- bytes.Clone(p):
	default:
	}
	return len(p), nil
}

// Close stops the queue and waits for the queued records, at most timeout. A
// write that is still blocked then stays behind until the process exits.
func (q *stderrQueue) Close(timeout time.Duration) {
	q.mu.Lock()
	if !q.closed {
		q.closed = true
		close(q.records)
	}
	q.mu.Unlock()
	select {
	case <-q.done:
	case <-time.After(timeout):
	}
}
