// SPDX-License-Identifier: Apache-2.0

package serve

import (
	"io"
	"sync"
	"time"
)

// outputQueue is the number of lines that wait for a slow client.
const outputQueue = 256

// output writes the lines in one goroutine. A client that does not read
// blocks the senders, but never the end of the server.
type output struct {
	lines   chan outputLine
	failed  func()
	done    chan struct{}
	abandon func()
	closed  chan struct{}
}

type outputLine struct {
	text  []byte
	ready <-chan struct{}
}

// newOutput starts the goroutine. failed is called when a write fails.
func newOutput(writer io.Writer, failed func()) *output {
	closed := make(chan struct{})
	o := &output{
		lines: make(chan outputLine, outputQueue), failed: failed, done: make(chan struct{}),
		closed: closed, abandon: sync.OnceFunc(func() { close(closed) }),
	}
	go o.write(writer)
	return o
}

func (o *output) write(writer io.Writer) {
	defer close(o.done)
	for line := range o.lines {
		if line.ready != nil {
			<-line.ready
		}
		if _, err := writer.Write(line.text); err != nil {
			// Nobody reads the answers, so the client is gone.
			o.abandon()
			o.failed()
			return
		}
	}
}

// send adds a line. It drops the line after abandon. If queued is set, it
// runs after the send attempt and before the writer can expose the line.
func (o *output) send(text []byte, queued func()) {
	var ready chan struct{}
	if queued != nil {
		ready = make(chan struct{})
	}
	select {
	case o.lines <- outputLine{text: text, ready: ready}:
	case <-o.closed:
	}
	if queued != nil {
		queued()
		close(ready)
	}
}

// flush writes the remaining lines, at most for this time. No send may follow.
func (o *output) flush(limit time.Duration) {
	close(o.lines)
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-o.done:
	case <-timer.C:
		o.abandon()
	}
}
