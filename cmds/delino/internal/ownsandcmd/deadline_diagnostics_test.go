// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// deadlineDiagnostic is the part of the diagnostic that the CLI prints when
// the deadline of the caller's context expires.
const deadlineDiagnostic = "context deadline exceeded"

// manualDeadlineContext is a context that the test expires on demand, as the
// deadline of a caller's context does: Err reports context.DeadlineExceeded
// after expire. It is not a standard library cancel context on purpose, so
// that nothing can read a different cause from it. A deadline that a timer
// triggers would expire at an unpredictable point of the held operation.
type manualDeadlineContext struct {
	deadline time.Time
	done     chan struct{}
	once     sync.Once
	mu       sync.Mutex
	err      error
}

func newManualDeadlineContext() *manualDeadlineContext {
	return &manualDeadlineContext{deadline: time.Now().Add(time.Hour), done: make(chan struct{})}
}

func (c *manualDeadlineContext) Deadline() (time.Time, bool) { return c.deadline, true }
func (c *manualDeadlineContext) Done() <-chan struct{}       { return c.done }
func (c *manualDeadlineContext) Value(any) any               { return nil }

func (c *manualDeadlineContext) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// expire ends the context with context.DeadlineExceeded.
func (c *manualDeadlineContext) expire() {
	c.once.Do(func() {
		c.mu.Lock()
		c.err = context.DeadlineExceeded
		c.mu.Unlock()
		close(c.done)
	})
}

// relayEvent returns a channel that closes when the fake control plane
// reports want on relayArrived.
func relayEvent(r *runner, want string) <-chan struct{} {
	ready := make(chan struct{})
	go func() {
		for event := range r.f.relayArrived {
			if event == want {
				close(ready)
				return
			}
		}
	}()
	return ready
}

// runUntilDeadline runs one invocation, expires the caller's deadline once
// ready closes and returns the result. The test fails when ready does not
// close or the command does not end after the deadline. stdout is the
// standard output of the invocation; when nil, a buffer is used.
func runUntilDeadline(t *testing.T, r *runner, stdin io.Reader, stdout io.Writer, ready <-chan struct{}, args ...string) result {
	t.Helper()
	ctx := newManualDeadlineContext()
	defer ctx.expire()
	var out, errb bytes.Buffer
	if stdout == nil {
		stdout = &out
	}
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, Env{
			Args:   args,
			Stdin:  stdin,
			Stdout: stdout,
			Stderr: &errb,
			LookupEnv: func(k string) (string, bool) {
				v, ok := r.env[k]
				return v, ok
			},
		})
	}()
	select {
	case <-ready:
	case code := <-done:
		t.Fatalf("the command ended with %d before the held operation was reached: stderr %q", code, errb.String())
	case <-time.After(20 * time.Second):
		t.Fatal("the held operation was not reached")
	}
	ctx.expire()
	select {
	case code := <-done:
		res := result{code: code, stderr: errb.String()}
		if sw, ok := stdout.(*execSignalWriter); ok {
			res.stdout = sw.String()
		} else {
			res.stdout = out.String()
		}
		return res
	case <-time.After(20 * time.Second):
		t.Fatal("the command did not end after the deadline")
	}
	return result{}
}

// checkDeadlineResult checks the ordinary error status, the deadline
// diagnostic and the absence of any interruption text.
func checkDeadlineResult(t *testing.T, res result) {
	t.Helper()
	if res.code != ExitError {
		t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d", res.code, res.stdout, res.stderr, ExitError)
	}
	if !strings.Contains(res.stderr, deadlineDiagnostic) || strings.Contains(res.stderr, "interrupted") {
		t.Fatalf("stderr %q; want the %q diagnostic and no interruption text", res.stderr, deadlineDiagnostic)
	}
}

// TestExecCallerDeadlineKeepsTheOrdinaryErrorStatus checks that a caller
// deadline that expires during sandbox exec exits with status 1 and reports
// the deadline, not an interruption, in text and JSON mode, whether the
// deadline expires during routing, before the started event or after it.
func TestExecCallerDeadlineKeepsTheOrdinaryErrorStatus(t *testing.T) {
	t.Parallel()
	for _, jsonMode := range []bool{false, true} {
		name := "text"
		marker := "ab"
		if jsonMode {
			name = "json"
			marker = `"data":"ab"`
		}
		t.Run(name+" routing blocked", func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			r.f.mu.Lock()
			r.f.authorizeHold = true
			r.f.mu.Unlock()
			args := append(formatArgs(jsonMode), "sandbox", "exec", r.f.sb, "--", "echo", "hello")
			res := runUntilDeadline(t, r, strings.NewReader(""), nil, relayEvent(r, "authorize"), args...)
			checkDeadlineResult(t, res)
			if res.stdout != "" {
				t.Fatalf("stdout %q, want empty", res.stdout)
			}
			if n := execCount(r); n != 0 {
				t.Fatalf("%d Exec requests reached the relay while routing was blocked, want 0", n)
			}
		})
		t.Run(name+" start event held back", func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			args := append(formatArgs(jsonMode), "sandbox", "exec", r.f.sb, "--", "stall-unstarted")
			res := runUntilDeadline(t, r, strings.NewReader(""), nil, relayEvent(r, "exec"), args...)
			checkDeadlineResult(t, res)
			if res.stdout != "" {
				t.Fatalf("stdout %q, want empty", res.stdout)
			}
		})
		t.Run(name+" start event delivered", func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			stdout := newExecSignalWriter(marker, nil)
			args := append(formatArgs(jsonMode), "sandbox", "exec", r.f.sb, "--", "stall-complete")
			res := runUntilDeadline(t, r, strings.NewReader(""), stdout, stdout.signal, args...)
			checkDeadlineResult(t, res)
			if jsonMode && !strings.Contains(res.stdout, `"event":"started"`) {
				t.Fatalf("stdout %q does not carry the started event", res.stdout)
			}
		})
	}
}

// TestExecJSONCallerDeadlineFlushesHeldBackBytes checks that a caller
// deadline writes the held-back bytes of an incomplete character in JSON mode,
// as an interrupt does, and that the text mode output stays unchanged.
func TestExecJSONCallerDeadlineFlushesHeldBackBytes(t *testing.T) {
	t.Parallel()
	t.Run("json", func(t *testing.T) {
		t.Parallel()
		r := newRunner(t)
		stdout := newExecSignalWriter(`"data":"a"`, nil)
		res := runUntilDeadline(t, r, strings.NewReader(""), stdout, stdout.signal, "--no-color", "--output", "json", "sandbox", "exec", r.f.sb, "--", "stall-partial")
		checkDeadlineResult(t, res)
		var got []string
		for _, event := range decodeExecJSONEvents(t, res.stdout) {
			if k, _ := event["event"].(string); k == "stdout" {
				got = append(got, event["data"].(string))
			}
		}
		if len(got) != 2 || got[0] != "a" || got[1] != "�" {
			t.Fatalf("stdout data %q, want the output and its replacement text (stdout %q)", got, res.stdout)
		}
	})
	t.Run("text", func(t *testing.T) {
		t.Parallel()
		r := newRunner(t)
		stdout := newExecSignalWriter("a", nil)
		res := runUntilDeadline(t, r, strings.NewReader(""), stdout, stdout.signal, "--no-color", "sandbox", "exec", r.f.sb, "--", "stall-partial")
		checkDeadlineResult(t, res)
		if res.stdout != "a\xe2\x82" {
			t.Fatalf("stdout %q, want the raw bytes", res.stdout)
		}
	})
}

// TestFileWriteCallerDeadlineKeepsTheOrdinaryErrorStatus checks that a caller
// deadline that expires during file write exits with status 1 and reports the
// deadline, not the interruption diagnostics, before and after the end of the
// source, in text and JSON mode.
func TestFileWriteCallerDeadlineKeepsTheOrdinaryErrorStatus(t *testing.T) {
	t.Parallel()
	const guestPath = "/tmp/held-final"
	for _, jsonMode := range []bool{false, true} {
		name := "text"
		if jsonMode {
			name = "json"
		}
		t.Run(name+" final reply held back", func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			r.f.mu.Lock()
			r.f.holdFinalReplyPath = guestPath
			r.f.mu.Unlock()
			args := append(formatArgs(jsonMode), "file", "write", r.f.sb, guestPath)
			res := runUntilDeadline(t, r, strings.NewReader("hello"), nil, relayEvent(r, "write-final"), args...)
			checkDeadlineResult(t, res)
			if res.stdout != "" {
				t.Fatalf("stdout %q, want empty", res.stdout)
			}
		})
		t.Run(name+" input blocked", func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			stdin := blockedStdin(t)
			args := append(formatArgs(jsonMode), "file", "write", r.f.sb, guestPath)
			res := runUntilDeadline(t, r, stdin, nil, stdin.started, args...)
			checkDeadlineResult(t, res)
			if res.stdout != "" {
				t.Fatalf("stdout %q, want empty", res.stdout)
			}
		})
		t.Run(name+" input blocked after data", func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			// The source delivers bytes and then blocks without reaching EOF.
			stdin := newNotifyReader(io.MultiReader(strings.NewReader("partial"), blockedStdin(t)))
			ready := make(chan struct{})
			go func() {
				<-stdin.started
				// Give the SDK time to consume the delivered bytes and block on
				// the next read; the diagnostic must not depend on that timing.
				time.Sleep(100 * time.Millisecond)
				close(ready)
			}()
			args := append(formatArgs(jsonMode), "file", "write", r.f.sb, guestPath)
			res := runUntilDeadline(t, r, stdin, nil, ready, args...)
			checkDeadlineResult(t, res)
			if res.stdout != "" {
				t.Fatalf("stdout %q, want empty", res.stdout)
			}
		})
	}
}
