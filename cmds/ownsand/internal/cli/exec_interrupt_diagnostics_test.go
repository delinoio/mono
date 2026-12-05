// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

const (
	// execUnconfirmedDiagnostic is the diagnostic of an interrupted exec whose
	// started event never arrived.
	execUnconfirmedDiagnostic = "error: interrupted; the command start is unconfirmed: it may or may not be running in the sandbox\n"
)

// runUntilRelayEvent runs one invocation, cancels its context once the fake
// control plane reports want on relayArrived, and returns the result. The test
// fails when the event does not arrive or the command does not end after the
// cancellation.
func runUntilRelayEvent(t *testing.T, r *runner, stdin io.Reader, want string, args ...string) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var out, errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, Env{
			Args:   args,
			Stdin:  stdin,
			Stdout: &out,
			Stderr: &errb,
			LookupEnv: func(k string) (string, bool) {
				v, ok := r.env[k]
				return v, ok
			},
		})
	}()
	timeout := time.After(20 * time.Second)
	for arrived := false; !arrived; {
		select {
		case event := <-r.f.relayArrived:
			arrived = event == want
		case code := <-done:
			t.Fatalf("the command ended with %d before the relay reported %q: stdout %q, stderr %q", code, want, out.String(), errb.String())
		case <-timeout:
			t.Fatalf("the relay did not report %q", want)
		}
	}
	cancel()
	select {
	case code := <-done:
		return result{code: code, stdout: out.String(), stderr: errb.String()}
	case <-time.After(20 * time.Second):
		t.Fatal("the command did not end after the cancellation")
	}
	return result{}
}

// formatArgs returns the global flags of one output format.
func formatArgs(jsonMode bool) []string {
	if jsonMode {
		return []string{"--no-color", "--format", "json"}
	}
	return []string{"--no-color"}
}

func execCount(r *runner) int {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	return len(r.f.execRequests)
}

// TestExecInterruptDiagnosticFollowsTheStartEvent checks that an interrupt
// reports the command as running only after the started event arrived, and
// otherwise reports the start as unconfirmed, in text and JSON mode.
func TestExecInterruptDiagnosticFollowsTheStartEvent(t *testing.T) {
	t.Parallel()
	for _, jsonMode := range []bool{false, true} {
		name := "text"
		if jsonMode {
			name = "json"
		}
		t.Run(name+" routing blocked", func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			r.f.mu.Lock()
			r.f.authorizeHold = true
			r.f.mu.Unlock()
			args := append(formatArgs(jsonMode), "sandbox", "exec", r.f.sb, "--", "echo", "hello")
			res := runUntilRelayEvent(t, r, strings.NewReader(""), "authorize", args...)
			if res.code != ExitInterrupted || res.stderr != execUnconfirmedDiagnostic || res.stdout != "" {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d, empty stdout, stderr %q", res.code, res.stdout, res.stderr, ExitInterrupted, execUnconfirmedDiagnostic)
			}
			if n := execCount(r); n != 0 {
				t.Fatalf("%d Exec requests reached the relay while routing was blocked, want 0", n)
			}
		})
		t.Run(name+" start event held back", func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			args := append(formatArgs(jsonMode), "sandbox", "exec", r.f.sb, "--", "stall-unstarted")
			res := runUntilRelayEvent(t, r, strings.NewReader(""), "exec", args...)
			if res.code != ExitInterrupted || res.stderr != execUnconfirmedDiagnostic || res.stdout != "" {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d, empty stdout, stderr %q", res.code, res.stdout, res.stderr, ExitInterrupted, execUnconfirmedDiagnostic)
			}
			if n := execCount(r); n != 1 {
				t.Fatalf("%d Exec requests reached the relay, want 1", n)
			}
		})
		t.Run(name+" start event delivered", func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			marker := "ab"
			if jsonMode {
				marker = `"data":"ab"`
			}
			stdout := newExecSignalWriter(marker, nil)
			args := append(formatArgs(jsonMode), "sandbox", "exec", r.f.sb, "--", "stall-complete")
			res := runExecInterrupted(t, r, stdout, args...)
			if res.code != ExitInterrupted || res.stderr != execInterruptDiagnostic {
				t.Fatalf("exit %d, stderr %q; want exit %d, stderr %q", res.code, res.stderr, ExitInterrupted, execInterruptDiagnostic)
			}
			if jsonMode && !strings.Contains(res.stdout, `"event":"started"`) {
				t.Fatalf("stdout %q does not carry the started event", res.stdout)
			}
		})
		t.Run(name+" success control", func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			res := r.run(append(formatArgs(jsonMode), "sandbox", "exec", r.f.sb, "--", "echo", "hello")...)
			if res.code != ExitOK || strings.Contains(res.stderr, "interrupted") || !strings.Contains(res.stdout, "hello") {
				t.Fatalf("exit %d, stdout %q, stderr %q; want a successful exec", res.code, res.stdout, res.stderr)
			}
		})
	}
}

// TestExecLocalWriteErrorBeatsTheInterruptDiagnostic checks that a
// failed local write keeps its ordinary error status when the caller cancels
// at the same time, also before the started event could set the flag.
func TestExecLocalWriteErrorBeatsTheInterruptDiagnostic(t *testing.T) {
	t.Parallel()
	for _, jsonMode := range []bool{false, true} {
		name := "text"
		if jsonMode {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			var stderr bytes.Buffer
			code := Run(ctx, Env{
				Args:   append(formatArgs(jsonMode), "sandbox", "exec", r.f.sb, "--", "echo", "hello"),
				Stdin:  strings.NewReader(""),
				Stdout: &cancelThenFailWriter{cancel: cancel, err: errDiskFull},
				Stderr: &stderr,
				LookupEnv: func(k string) (string, bool) {
					v, ok := r.env[k]
					return v, ok
				},
			})
			if want := "error: " + errDiskFull.Error() + "\n"; code != ExitError || stderr.String() != want {
				t.Fatalf("exit %d, stderr %q; want exit %d, stderr %q", code, stderr.String(), ExitError, want)
			}
		})
	}
}
