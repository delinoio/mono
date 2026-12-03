// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func TestExecJSONStdoutWriteErrorExitsWithError(t *testing.T) {
	r := newRunner(t)
	stdout := &firstWriteFails{err: errDiskFull}
	var stderr bytes.Buffer
	code := r.runWriters(stdout, &stderr, "--no-color", "--format", "json", "sandbox", "exec", r.f.sb, "--", "echo", "hello")
	if want := "error: " + errDiskFull.Error() + "\n"; code != ExitError || stdout.buf.Len() != 0 || stderr.String() != want {
		t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d, empty stdout and stderr %q", code, stdout.buf.String(), stderr.String(), ExitError, want)
	}
}

// TestExecTextStdoutWriteErrorExitsWithError checks that a failed write of the
// guest output to the local standard output exits with 1 and the write error
// on standard error, not as a data path failure.
func TestExecTextStdoutWriteErrorExitsWithError(t *testing.T) {
	r := newRunner(t)
	stdout := &failingWriter{failAfter: 0, err: errDiskFull}
	var stderr bytes.Buffer
	code := r.runWriters(stdout, &stderr, "sandbox", "exec", r.f.sb, "--", "echo", "hello")
	if code != ExitError {
		t.Fatalf("exit %d, want %d; stderr %q", code, ExitError, stderr.String())
	}
	if !strings.Contains(stderr.String(), errDiskFull.Error()) {
		t.Fatalf("stderr %q does not carry the write error", stderr.String())
	}
	if strings.Contains(stderr.String(), "data path") {
		t.Fatalf("stderr %q reports a data path failure", stderr.String())
	}
}

func TestExecTextStderrWriteErrorReportsDiagnostic(t *testing.T) {
	r := newRunner(t)
	var stdout bytes.Buffer
	stderr := &firstWriteFails{err: errDiskFull}
	code := r.runWriters(&stdout, stderr, "--no-color", "sandbox", "exec", r.f.sb, "--", "echo", "hello")
	if code != ExitError || stdout.String() != "hello\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.buf.String())
	}
	if want := "error: " + errDiskFull.Error() + "\n"; stderr.buf.String() != want {
		t.Fatalf("stderr %q, want %q", stderr.buf.String(), want)
	}
}

func TestExecTextStderrWriteErrorExitsWithoutDiagnostic(t *testing.T) {
	r := newRunner(t)
	var stdout bytes.Buffer
	stderr := &failingWriter{failAfter: 0, err: errDiskFull}
	code := r.runWriters(&stdout, stderr, "sandbox", "exec", r.f.sb, "--", "echo", "hello")
	if code != ExitError || stdout.String() != "hello\n" {
		t.Fatalf("exit %d, stdout %q", code, stdout.String())
	}
}

// TestExecTextDataPathFailureStillExits255 checks that a genuine data path
// failure keeps exit 255 and its diagnostic, and that a successful exec still
// streams the guest output and returns the guest exit status.
func TestExecTextDataPathFailureStillExits255(t *testing.T) {
	r := newRunner(t)
	res := r.run("sandbox", "exec", r.f.sb, "--", "denied")
	if res.code != 255 || !strings.Contains(res.stderr, "data path: ") {
		t.Fatalf("denied: exit %d stderr %q", res.code, res.stderr)
	}
	res = r.run("sandbox", "exec", r.f.sb, "--", "echo", "hello")
	if res.code != 0 || res.stdout != "hello\n" || res.stderr != "err\xff\n" {
		t.Fatalf("echo: %+v", res)
	}
	res = r.run("sandbox", "exec", r.f.sb, "--", "exit3")
	if res.code != 3 {
		t.Fatalf("exit3: %+v", res)
	}
}

// cancelThenFailWriter cancels the caller context and then fails the write, so
// that the cancellation is visible when the SDK returns the write error.
type cancelThenFailWriter struct {
	cancel context.CancelFunc
	err    error
}

func (w *cancelThenFailWriter) Write([]byte) (int, error) {
	w.cancel()
	return 0, w.err
}

// TestExecWriteErrorBeforeConcurrentCancelExitsWithError checks that a failed
// local write is reported with exit 1 even when the caller cancels at the same
// time, and that a cancellation without a write failure still exits 130.
func TestExecWriteErrorBeforeConcurrentCancelExitsWithError(t *testing.T) {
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
			args := []string{"--no-color"}
			if jsonMode {
				args = append(args, "--format", "json")
			}
			args = append(args, "sandbox", "exec", r.f.sb, "--", "echo", "hello")
			var stderr bytes.Buffer
			code := Run(ctx, Env{
				Args:   args,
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

	t.Run("pure cancellation", func(t *testing.T) {
		t.Parallel()
		r := newRunner(t)
		stdout := newExecSignalWriter("a", nil)
		res := runExecInterrupted(t, r, stdout, "--no-color", "sandbox", "exec", r.f.sb, "--", "stall-partial")
		if res.code != ExitInterrupted || res.stderr != execInterruptDiagnostic {
			t.Fatalf("exit %d, stderr %q; want exit %d, stderr %q", res.code, res.stderr, ExitInterrupted, execInterruptDiagnostic)
		}
	})
}
