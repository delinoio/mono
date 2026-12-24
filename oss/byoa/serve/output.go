// SPDX-License-Identifier: Apache-2.0

package serve

import (
	"io"
	"sync"
	"time"
)

const (
	// outputQueue is the number of lines that wait for a slow client.
	outputQueue = 256
	// flushTimeout is the time to write the last lines after a stop.
	flushTimeout = 2 * time.Second
)

// output writes the lines in one goroutine. A client that does not read
// blocks the senders, but never the end of the server.
type output struct {
	lines   chan []byte
	failed  func()
	done    chan struct{}
	abandon func()
	closed  chan struct{}
}

// newOutput starts the goroutine. failed is called when a write fails.
func newOutput(writer io.Writer, failed func()) *output {
	closed := make(chan struct{})
	o := &output{
		lines: make(chan []byte, outputQueue), failed: failed, done: make(chan struct{}),
		closed: closed, abandon: sync.OnceFunc(func() { close(closed) }),
	}
	go o.write(writer)
	return o
}

func (o *output) write(writer io.Writer) {
	defer close(o.done)
	for line := range o.lines {
		if _, err := writer.Write(line); err != nil {
			// Nobody reads the answers, so the client is gone.
			o.abandon()
			o.failed()
			return
		}
	}
}

// send adds a line. It drops the line after abandon.
func (o *output) send(line []byte) {
	select {
	case o.lines <- line:
	case <-o.closed:
	}
}

// flush writes the remaining lines. No send may follow.
func (o *output) flush() {
	close(o.lines)
	timer := time.NewTimer(flushTimeout)
	defer timer.Stop()
	select {
	case <-o.done:
	case <-timer.C:
		o.abandon()
	}
}
