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
	// writeMaybeCompletedDiagnostic is the diagnostic of an interrupted
	// upload whose source reader already returned io.EOF.
	writeMaybeCompletedDiagnostic = "error: interrupted; the write may have been completed in the sandbox: check the file before retrying\n"
	// writeNotFinishedDiagnostic is the diagnostic of an interrupted upload
	// that never read the end of its source.
	writeNotFinishedDiagnostic = "error: interrupted; the write was not finished\n"
)

// TestFileWriteInterruptDiagnosticFollowsTheSourceEnd checks that an interrupt
// after the source reader returned io.EOF does not claim that the write was
// not finished, because the relay applied the final chunk and only its reply
// is missing, and that an interrupt before the end of the source keeps the
// not finished claim.
func TestFileWriteInterruptDiagnosticFollowsTheSourceEnd(t *testing.T) {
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
			res := runUntilRelayEvent(t, r, strings.NewReader("hello"), "write-final", args...)
			if res.code != ExitInterrupted || res.stderr != writeMaybeCompletedDiagnostic || res.stdout != "" {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d, empty stdout, stderr %q", res.code, res.stdout, res.stderr, ExitInterrupted, writeMaybeCompletedDiagnostic)
			}
			if strings.Contains(res.stderr, "not finished") {
				t.Fatalf("stderr %q claims that the write was not finished", res.stderr)
			}
			// The fake applied the final chunk before the interrupt, which is
			// the case that the diagnostic must not rule out.
			r.f.mu.Lock()
			got := string(r.f.files[guestPath])
			r.f.mu.Unlock()
			if got != "hello" {
				t.Fatalf("guest file %q, want the published contents %q", got, "hello")
			}
		})
		t.Run(name+" input blocked", func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			args := append(formatArgs(jsonMode), "file", "write", r.f.sb, guestPath)
			res := runInterrupted(t, r, args...)
			if res.code != ExitInterrupted || res.stderr != writeNotFinishedDiagnostic || res.stdout != "" {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d, empty stdout, stderr %q", res.code, res.stdout, res.stderr, ExitInterrupted, writeNotFinishedDiagnostic)
			}
		})
		t.Run(name+" input blocked after data", func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			// The source delivers bytes and then blocks without reaching EOF.
			stdin := newNotifyReader(io.MultiReader(strings.NewReader("partial"), blockedStdin(t)))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var out, errb bytes.Buffer
			done := make(chan int, 1)
			go func() {
				done <- Run(ctx, Env{
					Args:   append(formatArgs(jsonMode), "file", "write", r.f.sb, guestPath),
					Stdin:  stdin,
					Stdout: &out,
					Stderr: &errb,
					LookupEnv: func(k string) (string, bool) {
						v, ok := r.env[k]
						return v, ok
					},
				})
			}()
			select {
			case <-stdin.started:
			case <-time.After(20 * time.Second):
				t.Fatal("the command did not read standard input")
			}
			// Give the SDK time to consume the delivered bytes and block on the
			// next read; the diagnostic must not depend on that timing.
			time.Sleep(100 * time.Millisecond)
			cancel()
			select {
			case code := <-done:
				if code != ExitInterrupted || errb.String() != writeNotFinishedDiagnostic || out.String() != "" {
					t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d, empty stdout, stderr %q", code, out.String(), errb.String(), ExitInterrupted, writeNotFinishedDiagnostic)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("the command did not end after the cancellation")
			}
		})
		t.Run(name+" success control", func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			r.stdin = "hello"
			res := r.run(append(formatArgs(jsonMode), "file", "write", r.f.sb, guestPath)...)
			if res.code != ExitOK || strings.Contains(res.stderr, "interrupted") {
				t.Fatalf("exit %d, stderr %q; want a successful write", res.code, res.stderr)
			}
			if jsonMode && !strings.Contains(res.stdout, `"size_bytes"`) {
				t.Fatalf("stdout %q does not carry the written size", res.stdout)
			}
			if !jsonMode && res.stderr != "Wrote 5 bytes.\n" {
				t.Fatalf("stderr %q, want the byte count", res.stderr)
			}
		})
	}
}

func TestEOFReaderRecordsTheEnd(t *testing.T) {
	t.Parallel()
	e := &eofReader{r: strings.NewReader("ab")}
	buf := make([]byte, 1)
	if _, err := e.Read(buf); err != nil || e.sawEOF() {
		t.Fatalf("first read: err %v, sawEOF %v; want no error and no EOF yet", err, e.sawEOF())
	}
	if _, err := e.Read(buf); err != nil || e.sawEOF() {
		t.Fatalf("second read: err %v, sawEOF %v; want no error and no EOF yet", err, e.sawEOF())
	}
	if _, err := e.Read(buf); err != io.EOF || !e.sawEOF() {
		t.Fatalf("third read: err %v, sawEOF %v; want EOF recorded", err, e.sawEOF())
	}
}
