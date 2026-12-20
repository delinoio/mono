// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"slices"
	"strings"
	"sync"

	"github.com/delinoio/mono/go/sandrun"
)

// Output windowing of exec results: the first 8 KiB and the last 24 KiB of
// the new output of each stream.
const (
	headBytes = 8 << 10
	tailBytes = 24 << 10
)

// Output is the new output of one stream.
type Output struct {
	// Text is the returned output, decoded as UTF-8 with invalid bytes
	// replaced.
	Text string `json:"text"`
	// From and To are the byte range of the new output in the stream.
	From int64 `json:"from"`
	To   int64 `json:"to"`
	// Omitted is the byte range that Text leaves out, if any. Read it with
	// exec_output while the guest keeps it.
	Omitted *sandrun.ByteRange `json:"omitted,omitempty"`
}

// Truncated reports output that the guest no longer keeps.
type Truncated struct {
	MissingStdout *sandrun.ByteRange `json:"missing_stdout,omitempty"`
	MissingStderr *sandrun.ByteRange `json:"missing_stderr,omitempty"`
}

type execResult struct {
	ExecID           string      `json:"exec_id"`
	Running          bool        `json:"running"`
	ExitCode         *int64      `json:"exit_code,omitempty"`
	Signal           *int32      `json:"signal,omitempty"`
	TimedOut         bool        `json:"timed_out,omitempty"`
	FailureReason    string      `json:"failure_reason,omitempty"`
	FailureMessage   string      `json:"failure_message,omitempty"`
	SandboxEnded     string      `json:"sandbox_ended,omitempty"`
	Stdout           Output      `json:"stdout"`
	Stderr           Output      `json:"stderr"`
	NextStdoutOffset int64       `json:"next_stdout_offset"`
	NextStderrOffset int64       `json:"next_stderr_offset"`
	OutputTruncated  []Truncated `json:"output_truncated,omitempty"`
	// MissingEnv names --pass-env variables that were not set; their
	// values are never returned.
	MissingEnv []string `json:"missing_env,omitempty"`
}

// window keeps the first headBytes and up to tailBytes after the last gap.
type window struct {
	from       int64
	next       int64
	head       []byte
	headBreaks []int // Index of the first byte after each gap within head.
	headEnd    int64
	tail       []byte
	total      int64
}

func (w *window) add(offset int64, data []byte) {
	w.next = offset + int64(len(data))
	w.total += int64(len(data))
	if n := min(headBytes-len(w.head), len(data)); n > 0 {
		if len(w.head) > 0 && w.headEnd != offset {
			w.headBreaks = append(w.headBreaks, len(w.head))
		}
		w.head = append(w.head, data[:n]...)
		w.headEnd = offset + int64(n)
		data = data[n:]
	}
	w.tail = append(w.tail, data...)
	if len(w.tail) > tailBytes {
		w.tail = append([]byte(nil), w.tail[len(w.tail)-tailBytes:]...)
	}
}

func (w *window) skipTo(offset int64) {
	if offset > w.next {
		w.next = offset
		// Keep the tail contiguous so its start is next minus its size.
		w.tail = w.tail[:0]
	}
}

func (w *window) output() Output {
	o := Output{From: w.from, To: w.next}
	tailStart := w.next - int64(len(w.tail))
	kept := int64(len(w.head) + len(w.tail))
	if w.total > kept {
		o.Omitted = &sandrun.ByteRange{From: w.headEnd, To: tailStart}
	}

	var text strings.Builder
	start := 0
	for _, end := range w.headBreaks {
		text.WriteString(strings.ToValidUTF8(string(w.head[start:end]), "�"))
		start = end
	}
	lastHead := string(w.head[start:])
	if o.Omitted == nil && w.headEnd == tailStart {
		text.WriteString(strings.ToValidUTF8(lastHead+string(w.tail), "�"))
	} else {
		text.WriteString(strings.ToValidUTF8(lastHead, "�"))
		if o.Omitted != nil {
			text.WriteString("\n[... output omitted ...]\n")
		}
		text.WriteString(strings.ToValidUTF8(string(w.tail), "�"))
	}
	o.Text = text.String()
	return o
}

// collector gathers the events of one tool call.
type collector struct {
	mu        sync.Mutex
	execID    string
	out, err  window
	truncated []Truncated
	confirmed chan struct{}
	once      sync.Once
}

func newCollector(so, se int64) *collector {
	return &collector{out: window{from: so, next: so}, err: window{from: se, next: se}, confirmed: make(chan struct{})}
}

// hasConfirmation reports whether the SDK delivered a callback. For an
// attach, the SDK delivers output or truncation and skips keepalives.
func (c *collector) hasConfirmation() bool {
	select {
	case <-c.confirmed:
		return true
	default:
		return false
	}
}

func (c *collector) on(ev sandrun.ExecEvent) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.execID = ev.ExecID
	c.once.Do(func() { close(c.confirmed) })
	switch ev.Kind {
	case sandrun.ExecEventStdout:
		c.out.add(ev.Offset, ev.Data)
	case sandrun.ExecEventStderr:
		c.err.add(ev.Offset, ev.Data)
	case sandrun.ExecEventOutputTruncated:
		t := Truncated{}
		if !ev.MissingStdout.Empty() {
			r := ev.MissingStdout
			t.MissingStdout = &r
			c.out.skipTo(r.To)
		}
		if !ev.MissingStderr.Empty() {
			r := ev.MissingStderr
			t.MissingStderr = &r
			c.err.skipTo(r.To)
		}
		c.truncated = append(c.truncated, t)
	}
	return nil
}

func (c *collector) result(execID string, res *sandrun.ExecResult) execResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := execResult{
		ExecID: execID, Stdout: c.out.output(), Stderr: c.err.output(),
		NextStdoutOffset: c.out.next, NextStderrOffset: c.err.next, OutputTruncated: slices.Clone(c.truncated),
	}
	if res == nil {
		r.Running = true
		return r
	}
	switch res.Kind {
	case sandrun.ExecResultExited:
		r.ExitCode, r.Signal, r.TimedOut = res.ExitCode, res.Signal, res.TimedOut
	case sandrun.ExecResultFailed:
		r.FailureReason = enumText(res.FailureReason, "EXEC_FAILURE_REASON_")
		r.FailureMessage = res.FailureMessage
	case sandrun.ExecResultSandboxEnded:
		r.SandboxEnded = res.SandboxEndReason
	}
	return r
}
