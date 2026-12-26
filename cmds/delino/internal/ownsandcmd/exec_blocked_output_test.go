// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package ownsandcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// pipeObserver forwards writes to a pipe, records the writes that returned and
// reports when a write of a large chunk begins: such a write blocks while no
// process reads the pipe.
type pipeObserver struct {
	w       io.Writer
	blocked chan struct{}

	mu        sync.Mutex
	delivered []byte
	once      sync.Once
}

func (p *pipeObserver) Write(b []byte) (int, error) {
	if len(b) >= fakeBigStdoutSize/8 {
		p.once.Do(func() { close(p.blocked) })
	}
	n, err := p.w.Write(b)
	p.mu.Lock()
	p.delivered = append(p.delivered, b[:n]...)
	p.mu.Unlock()
	return n, err
}

func (p *pipeObserver) deliveredText() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return string(p.delivered)
}

// blockedExecArgs returns the arguments of one exec of a fake command.
func blockedExecArgs(r *runner, jsonMode bool, command string) []string {
	return append(formatArgs(jsonMode), "sandbox", "exec", r.f.sb, "--", command)
}

// runWithStdout runs one invocation on ctx with stdout as standard output.
func runWithStdout(ctx context.Context, r *runner, stdout io.Writer, args []string) result {
	var stderr bytes.Buffer
	code := Run(ctx, Env{
		Args:   args,
		Stdin:  strings.NewReader(""),
		Stdout: stdout,
		Stderr: &stderr,
		LookupEnv: func(k string) (string, bool) {
			v, ok := r.env[k]
			return v, ok
		},
	})
	return result{code: code, stderr: stderr.String()}
}

// TestExecInterruptWhileOutputIsBlocked sends one interrupt while a write to a
// full standard output pipe is blocked, with a reader that stays open but
// never reads.
func TestExecInterruptWhileOutputIsBlocked(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		command string
		json    bool
		// stdout is the stdout text of the events that the pipe acknowledged.
		stdout []string
	}{
		{name: "text", command: "stall-big-stdout"},
		{name: "json", command: "stall-big-stdout", json: true, stdout: []string{"0:ok\n"}},
		// The incomplete character of the first chunk is pending in the
		// decoder when the write of the completing chunk blocks.
		{name: "json with a pending character", command: "stall-big-stdout-pending", json: true, stdout: []string{"0:ok"}},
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

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			observer := &pipeObserver{w: pw, blocked: make(chan struct{})}
			done := make(chan result, 1)
			go func() { done <- runWithStdout(ctx, r, observer, blockedExecArgs(r, tc.json, tc.command)) }()
			select {
			case <-observer.blocked:
			case <-time.After(10 * time.Second):
				t.Fatal("the command did not start the write that fills the pipe")
			}
			cancel() // The one interrupt.
			var got result
			select {
			case got = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the command did not exit after one interrupt while standard output was blocked")
			}
			if got.code != ExitInterrupted || got.stderr != execInterruptDiagnostic {
				t.Fatalf("exit %d, stderr %q; want exit %d, stderr %q", got.code, got.stderr, ExitInterrupted, execInterruptDiagnostic)
			}
			delivered := observer.deliveredText()
			if !tc.json {
				if delivered != "ok\n" {
					t.Fatalf("acknowledged output = %q, want %q", delivered, "ok\n")
				}
				return
			}
			var stdout []string
			for _, event := range decodeExecJSONEvents(t, delivered) {
				if k, _ := event["event"].(string); k == "stdout" {
					stdout = append(stdout, formatExecJSONOutput(event))
				}
			}
			if strings.Join(stdout, "|") != strings.Join(tc.stdout, "|") {
				t.Fatalf("acknowledged stdout events = %q, want %q (output %q)", stdout, tc.stdout, delivered)
			}
		})
	}
}

// formatExecJSONOutput returns the offset and text of a JSON stdout event.
func formatExecJSONOutput(event map[string]any) string {
	off, _ := event["offset"].(float64)
	text, _ := event["data"].(string)
	return fmt.Sprintf("%d:%s", int(off), text)
}

// TestExecOutputPipeControls covers a reader that drains the pipe and a reader
// that closed it: neither involves an interrupt.
func TestExecOutputPipeControls(t *testing.T) {
	t.Parallel()
	for _, jsonMode := range []bool{false, true} {
		name := "text"
		if jsonMode {
			name = "json"
		}
		t.Run("draining reader "+name, func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			pr, pw, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { pr.Close() })
			var read bytes.Buffer
			readDone := make(chan struct{})
			go func() {
				defer close(readDone)
				_, _ = io.Copy(&read, pr)
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			got := runWithStdout(ctx, r, pw, blockedExecArgs(r, jsonMode, "big-stdout"))
			pw.Close()
			<-readDone
			if got.code != ExitOK || got.stderr != "" {
				t.Fatalf("exit %d, stderr %q; want 0 and no diagnostic", got.code, got.stderr)
			}
			if !jsonMode && read.String() != "ok\n"+strings.Repeat("x", fakeBigStdoutSize) {
				t.Fatalf("read %d bytes, want the complete output", read.Len())
			}
			if jsonMode && (!strings.Contains(read.String(), `"data":"ok\n"`) || !strings.Contains(read.String(), `"event":"exited"`)) {
				t.Fatalf("JSON output lacks the output or the result: %.200s", read.String())
			}
		})
		t.Run("closed reader "+name, func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			pr, pw, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { pw.Close() })
			pr.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			got := runWithStdout(ctx, r, pw, blockedExecArgs(r, jsonMode, "big-stdout"))
			if got.code != ExitError || !strings.Contains(got.stderr, "broken pipe") || strings.Contains(got.stderr, "interrupted") {
				t.Fatalf("exit %d, stderr %q; want exit %d and a broken pipe error", got.code, got.stderr, ExitError)
			}
		})
	}
}

// TestExecBinaryFirstSIGINTWhileOutputIsBlocked runs the built delino binary
// against the fake service with a standard output pipe that is full and that
// the reader holds open without reading. One SIGINT must end the command with
// 130 while the pipe is still held. A reader that closes the pipe is the
// control: the command exits with 1 and the write error.
func TestExecBinaryFirstSIGINTWhileOutputIsBlocked(t *testing.T) {
	t.Parallel()
	binary := filepath.Join(t.TempDir(), "delino")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "github.com/delinoio/mono/cmds/delino")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build delino: %v\n%s", err, output)
	}

	start := func(t *testing.T, r *runner, stdout *os.File, args []string) (*exec.Cmd, *bytes.Buffer) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), binary, append([]string{"ownsand"}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		for k, v := range r.env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		var stderr bytes.Buffer
		cmd.Stdout = stdout
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			t.Fatalf("start delino: %v", err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		return cmd, &stderr
	}

	for _, tc := range []struct {
		name    string
		command string
		json    bool
	}{
		{name: "text", command: "stall-big-stdout"},
		{name: "json", command: "stall-big-stdout", json: true},
		{name: "json with a pending character", command: "stall-big-stdout-pending", json: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			pr, pw, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer pw.Close()
			defer pr.Close()
			cmd, stderr := start(t, r, pw, blockedExecArgs(r, tc.json, tc.command))
			// The child holds its own copy of the write end.
			if err := pw.Close(); err != nil {
				t.Fatal(err)
			}
			waitForFullPipe(t, pr)

			if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
				t.Fatalf("send SIGINT: %v", err)
			}
			waited := make(chan error, 1)
			go func() { waited <- cmd.Wait() }()
			select {
			case err := <-waited:
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) || exitErr.ExitCode() != ExitInterrupted {
					t.Fatalf("ownsand ended with %v, want exit %d (stderr %q)", err, ExitInterrupted, stderr.String())
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("ownsand did not end after one SIGINT while standard output was blocked (stderr %q)", stderr.String())
			}
			if !strings.Contains(stderr.String(), "interrupted; the command keeps running in the sandbox") {
				t.Fatalf("stderr %q lacks the interrupt diagnostic", stderr.String())
			}
		})
	}

	t.Run("closed reader", func(t *testing.T) {
		t.Parallel()
		r := newRunner(t)
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer pw.Close()
		pr.Close()
		cmd, stderr := start(t, r, pw, blockedExecArgs(r, false, "big-stdout"))
		err = cmd.Wait()
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != ExitError || !strings.Contains(stderr.String(), "broken pipe") {
			t.Fatalf("ownsand ended with %v, stderr %q; want exit %d and a broken pipe error", err, stderr.String(), ExitError)
		}
	})
}

// waitForFullPipe waits until the reader end of a pipe holds data that no
// longer grows: the writer is blocked on a full pipe.
func waitForFullPipe(t *testing.T, pr *os.File) {
	t.Helper()
	raw, err := pr.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	queued := func() int {
		var n int
		if err := raw.Control(func(fd uintptr) {
			n, _ = unix.IoctlGetInt(int(fd), pipeQueuedRequest)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const minimum = 8 << 10
	deadline := time.Now().Add(20 * time.Second)
	last, stableSince := -1, time.Now()
	for time.Now().Before(deadline) {
		n := queued()
		if n != last {
			last, stableSince = n, time.Now()
		} else if n >= minimum && time.Since(stableSince) > 500*time.Millisecond {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the standard output pipe did not fill (holds %d bytes)", last)
}
