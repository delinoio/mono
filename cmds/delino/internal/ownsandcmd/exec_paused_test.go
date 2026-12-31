// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func pausedExecLine(sandboxID string) string {
	return fmt.Sprintf("Sandbox %s is paused; waiting until it resumes. Run \"delino ownsand sandbox resume %s\" to resume it, or press Ctrl-C to stop.\n", sandboxID, sandboxID)
}

// runPausedExec runs args on a paused sandbox and calls onLine once the CLI
// reported the wait.
func runPausedExec(t *testing.T, r *runner, onLine func(cancel context.CancelFunc), args ...string) result {
	t.Helper()
	r.f.setSandboxState(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	stdout := newExecSignalWriter("\x00no marker", nil)
	stderr := newExecSignalWriter("is paused", nil)
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, Env{
			Args:   args,
			Stdin:  strings.NewReader(""),
			Stdout: stdout,
			Stderr: stderr,
			LookupEnv: func(k string) (string, bool) {
				v, ok := r.env[k]
				return v, ok
			},
		})
	}()
	select {
	case <-stderr.signal:
	case code := <-done:
		t.Fatalf("exec ended before it reported the wait: exit %d, stderr %q", code, stderr.String())
	}
	onLine(cancel)
	code := <-done
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// TestExecReportsPausedSandbox checks that a wait for a paused sandbox prints
// one line to standard error and changes nothing else.
func TestExecReportsPausedSandbox(t *testing.T) {
	t.Parallel()
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			r := newRunner(t)
			args := []string{"--no-color", "--output", format, "sandbox", "exec", r.f.sb, "--", "exit3"}
			running := r.run(args...)
			if running.stderr != "" {
				t.Fatalf("running sandbox: stderr %q, want empty", running.stderr)
			}
			res := runPausedExec(t, r, func(context.CancelFunc) {
				r.f.setSandboxState(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
			}, args...)
			// Only the generated exec ID differs between the two runs.
			r.f.mu.Lock()
			ids := r.f.execIDs
			r.f.mu.Unlock()
			if len(ids) != 2 {
				t.Fatalf("%d admitted exec requests, want 2", len(ids))
			}
			want := strings.ReplaceAll(running.stdout, ids[0], ids[1])
			if res.code != running.code || res.stdout != want || res.stderr != pausedExecLine(r.f.sb) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d, stdout %q, stderr %q",
					res.code, res.stdout, res.stderr, running.code, want, pausedExecLine(r.f.sb))
			}
		})
	}
}

func TestExecInterruptedWhilePaused(t *testing.T) {
	t.Parallel()
	r := newRunner(t)
	res := runPausedExec(t, r, func(cancel context.CancelFunc) { cancel() },
		"--no-color", "sandbox", "exec", r.f.sb, "--", "exit3")
	want := pausedExecLine(r.f.sb) + "error: interrupted; the command start was not confirmed: it may or may not be running in the sandbox\n"
	if res.code != ExitInterrupted || res.stdout != "" || res.stderr != want {
		t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d and stderr %q", res.code, res.stdout, res.stderr, ExitInterrupted, want)
	}
}
