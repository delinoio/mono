// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package ownsandcmd

import (
	"os"
	"strings"
	"testing"
	"time"
)

// TestExecCallerDeadlineWhileOutputIsBlocked expires the caller's deadline
// while a write to a full standard output pipe is blocked, with a reader that
// stays open but never reads. The abandoned write is not the error to report:
// the command exits with the ordinary error status and the deadline.
func TestExecCallerDeadlineWhileOutputIsBlocked(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		json bool
	}{
		{name: "text"},
		{name: "json", json: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			pr, pw, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			// Close the reader first: it ends the abandoned blocked write.
			t.Cleanup(func() { pw.Close() })
			t.Cleanup(func() { pr.Close() })

			ctx := newManualDeadlineContext()
			defer ctx.expire()
			observer := &pipeObserver{w: pw, blocked: make(chan struct{})}
			done := make(chan result, 1)
			go func() { done <- runWithStdout(ctx, r, observer, blockedExecArgs(r, tc.json, "stall-big-stdout")) }()
			select {
			case <-observer.blocked:
			case <-time.After(10 * time.Second):
				t.Fatal("the command did not start the write that fills the pipe")
			}
			ctx.expire()
			var got result
			select {
			case got = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the command did not exit after the deadline while standard output was blocked")
			}
			if got.code != ExitError || !strings.Contains(got.stderr, deadlineDiagnostic) || strings.Contains(got.stderr, "interrupted") || strings.Contains(got.stderr, "abandoned") {
				t.Fatalf("exit %d, stderr %q; want exit %d and the %q diagnostic", got.code, got.stderr, ExitError, deadlineDiagnostic)
			}
		})
	}
}
