// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// typedAheadPause is the time without a line after which no typed line waits.
const typedAheadPause = 200 * time.Millisecond

// terminal shows the events of a run in their order and asks the permission
// requests. One goroutine writes everything. While a question is open, the
// later events wait, so that nothing separates an action from its answer.
type terminal struct {
	printer *printer
	output  io.Writer
	// input is nil when nobody can answer.
	input io.Reader
	// answer must not wait for the terminal.
	answer func(requestID, optionID string)

	mu      sync.Mutex
	changed *sync.Cond
	waiting []terminalEvent
	ended   bool
	// open has the requests without a permission_resolved event.
	open map[string]chan struct{}
	// lines gets the input of the open question. It is nil without a question,
	// so a line that the user typed for an earlier question answers no other.
	lines chan string

	// start starts to read the input. It does so only once.
	start    func()
	inputEnd chan struct{}
	done     chan struct{}
}

type terminalEvent struct {
	event *byoav1.RunEvent
	// closed ends the question of a permission request.
	closed <-chan struct{}
}

func newTerminal(printer *printer, input io.Reader, output io.Writer, answer func(requestID, optionID string)) *terminal {
	t := &terminal{
		printer: printer, output: output, input: input, answer: answer,
		open: map[string]chan struct{}{}, inputEnd: make(chan struct{}), done: make(chan struct{}),
	}
	t.changed = sync.NewCond(&t.mu)
	// Read only after the first question, because a read stops a program in the
	// background.
	t.start = sync.OnceFunc(t.dropTypedAhead)
	go t.show()
	return t
}

// event adds an event. It does not wait for the user.
func (t *terminal) event(event *byoav1.RunEvent) {
	t.mu.Lock()
	defer t.mu.Unlock()
	next := terminalEvent{event: event}
	if request := event.GetPermissionRequest(); request != nil {
		closed := make(chan struct{})
		t.open[request.GetPermissionRequestId()] = closed
		next.closed = closed
	}
	if id := event.GetPermissionResolved().GetPermissionRequestId(); t.open[id] != nil {
		close(t.open[id])
		delete(t.open, id)
	}
	t.waiting = append(t.waiting, next)
	t.changed.Signal()
}

// end shows the remaining events. No event may follow, and all permission
// requests must be closed.
func (t *terminal) end() {
	t.mu.Lock()
	t.ended = true
	t.changed.Signal()
	t.mu.Unlock()
	<-t.done
	t.printer.end()
}

func (t *terminal) show() {
	defer close(t.done)
	for {
		t.mu.Lock()
		for len(t.waiting) == 0 && !t.ended {
			t.changed.Wait()
		}
		if len(t.waiting) == 0 {
			t.mu.Unlock()
			return
		}
		next := t.waiting[0]
		t.waiting = t.waiting[1:]
		t.mu.Unlock()

		request := next.event.GetPermissionRequest()
		if request == nil {
			t.printer.event(next.event)
			continue
		}
		// The agent can withdraw a request before its turn.
		if isClosed(next.closed) {
			continue
		}
		t.printer.permission(request)
		if t.input != nil {
			t.ask(request, next.closed)
			continue
		}
		t.printer.note("Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.")
		t.answer(request.GetPermissionRequestId(), rejection(request))
	}
}

func (t *terminal) ask(request *byoav1.PermissionRequest, closed <-chan struct{}) {
	for i, option := range request.GetOptions() {
		fmt.Fprintf(t.output, "  %d) %s\n", i+1, printableLine(option.GetLabel()))
	}
	// The first question starts the reader. Do this before the question opens,
	// so that a line typed earlier cannot answer it.
	t.start()
	lines := make(chan string, 16)
	t.setLines(lines)
	defer t.setLines(nil)
	for {
		fmt.Fprint(t.output, "Select an option: ")
		line, open := t.next(lines, closed)
		if isClosed(closed) {
			fmt.Fprintln(t.output, "\nThe request closed.")
			return
		}
		if !open {
			fmt.Fprintln(t.output)
			t.answer(request.GetPermissionRequestId(), rejection(request))
			return
		}
		number, err := strconv.Atoi(strings.TrimSpace(line))
		if err == nil && number >= 1 && number <= len(request.GetOptions()) {
			t.answer(request.GetPermissionRequestId(), request.GetOptions()[number-1].GetOptionId())
			return
		}
	}
}

// dropTypedAhead starts the reader and drops the lines that already wait, so
// that they cannot answer the first question. Later lines need no such step,
// because the reader then takes each line when it arrives.
//
// The pause is a workaround: Go has no portable call that tells whether input
// waits or that discards the input of a terminal. A line that the system
// delivers only after the pause counts as typed for the question. Remove the
// pause when byoa can discard the input on Linux, macOS and Windows.
func (t *terminal) dropTypedAhead() {
	lines := make(chan string, 1)
	t.setLines(lines)
	defer t.setLines(nil)
	go t.readLines()
	for {
		select {
		case <-lines:
		case <-t.inputEnd:
			return
		case <-time.After(typedAheadPause):
			return
		}
	}
}

// next returns the next line. open is false after the end of the input or of
// the request.
func (t *terminal) next(lines <-chan string, closed <-chan struct{}) (line string, open bool) {
	select {
	case line = <-lines:
		return line, true
	case <-closed:
		return "", false
	case <-t.inputEnd:
		// The last lines arrived before the end.
		select {
		case line = <-lines:
			return line, true
		default:
			return "", false
		}
	}
}

func (t *terminal) setLines(lines chan string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines = lines
}

func (t *terminal) readLines() {
	defer close(t.inputEnd)
	scanner := bufio.NewScanner(t.input)
	for scanner.Scan() {
		t.mu.Lock()
		select {
		case t.lines <- scanner.Text():
		default:
		}
		t.mu.Unlock()
	}
}

func isClosed(channel <-chan struct{}) bool {
	select {
	case <-channel:
		return true
	default:
		return false
	}
}
