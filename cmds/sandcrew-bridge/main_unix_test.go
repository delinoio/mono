// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/bridge"
)

// envReexecMain makes the test binary run the real main function, so a test
// can observe process-level behavior such as SIGPIPE that run cannot show.
const envReexecMain = "SANDCREW_BRIDGE_TEST_REEXEC_MAIN"

// reexecHoldAfterRun makes the re-executed main write its exit marker and wait
// until stdin closes after run returned, so a test can send the signal inside
// the exit window deterministically. The wait does not depend on the context
// of the signals: a run that already released them must not end the wait.
const envReexecMarker = "SANDCREW_BRIDGE_TEST_REEXEC_MARKER"

const reexecHoldAfterRun = "hold-after-run"

func TestMain(m *testing.M) {
	switch os.Getenv(envReexecMain) {
	case "1":
		main()
		return
	case reexecHoldAfterRun:
		marker := os.Getenv(envReexecMarker)
		code := execute(func(context.Context) {
			if err := os.WriteFile(marker, nil, 0o644); err != nil {
				panic(err)
			}
			io.Copy(io.Discard, os.Stdin)
		})
		os.Exit(int(code))
	}
	os.Exit(m.Run())
}

// runBridgeProcess starts the bridge on a state directory without start.json,
// which fails fast with exit code 2 after writing to stdout and stderr. It
// closes the read end of the selected stream before the bridge starts, so
// every bridge write to that stream hits a closed pipe.
func runBridgeProcess(t *testing.T, closeStream string) (*exec.ExitError, string) {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "run", "--state-dir", dir)
	cmd.Env = append(os.Environ(), envReexecMain+"=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	var closed *os.File
	switch closeStream {
	case "stdout":
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		r.Close()
		closed, cmd.Stdout = w, w
	case "stderr":
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		r.Close()
		closed, cmd.Stderr = w, w
	}
	err := cmd.Run()
	if closed != nil {
		closed.Close()
	}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		t.Fatal(err)
	}
	log, readErr := os.ReadFile(filepath.Join(dir, "bridge.log"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	return exitErr, string(log)
}

func TestBridgeSurvivesClosedStdioReaders(t *testing.T) {
	t.Parallel()
	for _, stream := range []string{"none", "stdout", "stderr"} {
		t.Run(stream, func(t *testing.T) {
			t.Parallel()
			exitErr, log := runBridgeProcess(t, stream)
			if exitErr == nil {
				t.Fatal("bridge exited 0, want the start failure code")
			}
			status, ok := exitErr.Sys().(syscall.WaitStatus)
			if !ok || status.Signaled() {
				t.Fatalf("bridge ended by signal: %v", exitErr)
			}
			if got := status.ExitStatus(); got != int(bridge.ExitStartFailed) {
				t.Fatalf("exit code %d, want %d", got, bridge.ExitStartFailed)
			}
			for _, record := range []string{`"msg":"start failed"`, `"msg":"bridge exiting"`} {
				if !bytes.Contains([]byte(log), []byte(record)) {
					t.Errorf("bridge.log missing %s: %s", record, log)
				}
			}
		})
	}
}

// TestBridgeSurvivesClosedStderrWhenLogFileCannotOpen covers the double
// failure: bridge.log cannot be opened, so run writes that failure to stderr,
// and the stderr reader is already closed. SIGPIPE must already be ignored at
// that first write, so the bridge still opens events.jsonl, emits its startup
// event and ends with the start failure code.
func TestBridgeSurvivesClosedStderrWhenLogFileCannotOpen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// A directory in place of bridge.log makes logfile.Open fail.
	if err := os.Mkdir(filepath.Join(dir, "bridge.log"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	defer w.Close()
	cmd := exec.Command(os.Args[0], "run", "--state-dir", dir)
	cmd.Env = append(os.Environ(), envReexecMain+"=1")
	cmd.Stdout, cmd.Stderr = nil, w
	err = cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("bridge run error %v, want the start failure exit", err)
	}
	status, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok || status.Signaled() {
		t.Fatalf("bridge ended by signal: %v", exitErr)
	}
	if got := status.ExitStatus(); got != int(bridge.ExitStartFailed) {
		t.Fatalf("exit code %d, want %d", got, bridge.ExitStartFailed)
	}
	events, err := os.ReadFile(filepath.Join(dir, bridge.EventsFileName))
	if err != nil {
		t.Fatalf("events.jsonl not written: %v", err)
	}
	if !bytes.Contains(events, []byte("hello")) {
		t.Errorf("events.jsonl missing the startup event: %s", events)
	}
}

// TestBridgeKeepsUsageExitCodeWithClosedStderr covers the invalid-argument
// paths, which write the usage text before the run command starts. SIGPIPE
// must already be ignored at that write, or a closed stderr reader ends the
// process by the signal instead of with the documented exit code. A captured
// stderr is the control.
func TestBridgeKeepsUsageExitCodeWithClosedStderr(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		args []string
	}{
		{"no arguments", nil},
		{"version with an argument", []string{"version", "--x"}},
		{"unknown subcommand", []string{"serve"}},
	} {
		for _, closed := range []bool{true, false} {
			name := tt.name + "/captured stderr"
			if closed {
				name = tt.name + "/closed stderr"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				cmd := exec.Command(os.Args[0], tt.args...)
				cmd.Env = append(os.Environ(), envReexecMain+"=1")
				var stderr bytes.Buffer
				cmd.Stderr = &stderr
				if closed {
					r, w, err := os.Pipe()
					if err != nil {
						t.Fatal(err)
					}
					r.Close()
					defer w.Close()
					cmd.Stderr = w
				}
				err := cmd.Run()
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					t.Fatalf("bridge run error %v, want the usage exit", err)
				}
				status, ok := exitErr.Sys().(syscall.WaitStatus)
				if !ok || status.Signaled() {
					t.Fatalf("bridge ended by signal: %v", exitErr)
				}
				if got := status.ExitStatus(); got != int(bridge.ExitUsage) {
					t.Fatalf("exit code %d, want %d", got, bridge.ExitUsage)
				}
				if !closed && stderr.String() != usage {
					t.Errorf("stderr %q, want the usage text", stderr.String())
				}
			})
		}
	}
}

// fillPipe writes to w until the pipe is full, so the next write blocks until
// somebody reads. It returns the number of bytes written.
func fillPipe(t *testing.T, w *os.File) int {
	t.Helper()
	defer w.SetWriteDeadline(time.Time{})
	chunk := make([]byte, 4096)
	total := 0
	for {
		if err := w.SetWriteDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		n, err := w.Write(chunk)
		total += n
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return total
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestBridgeShutsDownWhileStdoutIsBlocked starts the bridge on a full stdout
// pipe that stays open and unread, waits until the startup event reached the
// event log, and sends a stop signal. The bridge must exit with 0 within a
// bound, like it does with a stdout that drains. The state directory has no
// start.json, so the stop follows the start failure: the bridge ends with
// exit code 0 or the start failure code, never by the signal or a hang.
func TestBridgeShutsDownWhileStdoutIsBlocked(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		signal os.Signal
		block  bool
	}{
		{"SIGTERM", syscall.SIGTERM, true},
		{"SIGINT", syscall.SIGINT, true},
		{"readable stdout", syscall.SIGTERM, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			defer w.Close()
			if tt.block {
				if filled := fillPipe(t, w); filled == 0 {
					t.Fatal("pipe took no bytes")
				}
			} else {
				// A reader that drains: the control case.
				go io.Copy(io.Discard, r)
			}
			cmd := exec.Command(os.Args[0], "run", "--state-dir", dir)
			cmd.Env = append(os.Environ(), envReexecMain+"=1")
			cmd.Stdout = w
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()
			defer cmd.Process.Kill()

			events := filepath.Join(dir, bridge.EventsFileName)
			deadline := time.Now().Add(10 * time.Second)
			for {
				data, _ := os.ReadFile(events)
				if bytes.Contains(data, []byte("hello")) {
					break
				}
				select {
				case err := <-exited:
					if tt.block {
						t.Fatalf("bridge ended before the signal: %v", err)
					}
					// The control run can end by itself before the signal;
					// the start failure exit is the other valid result.
					return
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("hello did not reach events.jsonl")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := cmd.Process.Signal(tt.signal); err != nil && tt.block {
				t.Fatal(err)
			}
			select {
			case err := <-exited:
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					status := exitErr.Sys().(syscall.WaitStatus)
					if status.Signaled() || status.ExitStatus() != int(bridge.ExitStartFailed) {
						t.Fatalf("bridge ended with %v, want exit 0 or the start failure code", exitErr)
					}
				} else if err != nil {
					t.Fatal(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("bridge did not exit within 10s of the stop signal with a blocked stdout")
			}
		})
	}
}

// TestBridgeKeepsExitCodeWhenStopArrivesAfterRun covers the exit window: run
// returned its exit code, and the process has not exited yet. The stop signals
// must stay handled there, so the process ends with that exit code and not by
// the signal. The state directory has no start.json, so the exit code is the
// start failure code. The re-executed main holds the process in the window and
// writes a marker, so the signal always arrives inside it.
func TestBridgeKeepsExitCodeWhenStopArrivesAfterRun(t *testing.T) {
	t.Parallel()
	for _, sig := range []os.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			marker := filepath.Join(t.TempDir(), "run-returned")
			cmd := exec.Command(os.Args[0], "run", "--state-dir", dir)
			cmd.Env = append(os.Environ(), envReexecMain+"="+reexecHoldAfterRun, envReexecMarker+"="+marker)
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()
			defer cmd.Process.Kill()

			deadline := time.Now().Add(10 * time.Second)
			for {
				if _, err := os.Stat(marker); err == nil {
					break
				}
				select {
				case err := <-exited:
					t.Fatalf("bridge ended before run returned: %v", err)
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("run did not return within 10s")
				}
				time.Sleep(5 * time.Millisecond)
			}
			// The kill call returns after the kernel queued the signal, and the
			// process still waits on stdin, so the signal is delivered inside
			// the exit window before the process can end by itself.
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			stdin.Close()
			select {
			case err := <-exited:
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					t.Fatalf("bridge run error %v, want the start failure exit", err)
				}
				status := exitErr.Sys().(syscall.WaitStatus)
				if status.Signaled() || status.ExitStatus() != int(bridge.ExitStartFailed) {
					t.Fatalf("bridge ended with %v, want the start failure code", exitErr)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("bridge did not exit within 10s of the stop signal")
			}
		})
	}
}

// TestBridgeExitsWhileStderrIsBlocked starts the bridge on a full stderr pipe
// that stays open and unread. The state directory has no start.json, so the
// bridge must end by itself with the start failure code and keep the
// diagnostic in bridge.log and the error event in events.jsonl. A stderr that
// drains is the control. TestBridgeSurvivesClosedStdioReaders covers a closed
// stderr.
func TestBridgeExitsWhileStderrIsBlocked(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name      string
		block     bool
		noLogFile bool
	}{
		{name: "blocked stderr", block: true},
		{name: "blocked stderr without bridge.log", block: true, noLogFile: true},
		{name: "drained stderr"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if tt.noLogFile {
				// A directory in place of bridge.log makes logfile.Open fail,
				// so the first diagnostic is the open failure message.
				if err := os.Mkdir(filepath.Join(dir, "bridge.log"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			defer w.Close()
			var stderr bytes.Buffer
			drained := make(chan struct{})
			if tt.block {
				if filled := fillPipe(t, w); filled == 0 {
					t.Fatal("pipe took no bytes")
				}
			} else {
				go func() {
					defer close(drained)
					io.Copy(&stderr, r)
				}()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "run", "--state-dir", dir)
			cmd.Env = append(os.Environ(), envReexecMain+"=1")
			cmd.Stderr = w
			err = cmd.Run()
			if ctx.Err() != nil {
				t.Fatal("bridge did not exit within 10s with a blocked stderr")
			}
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) {
				t.Fatalf("bridge run error %v, want the start failure exit", err)
			}
			if status := exitErr.Sys().(syscall.WaitStatus); status.Signaled() || status.ExitStatus() != int(bridge.ExitStartFailed) {
				t.Fatalf("bridge ended with %v, want the start failure code", exitErr)
			}
			events, err := os.ReadFile(filepath.Join(dir, bridge.EventsFileName))
			if err != nil || !bytes.Contains(events, []byte("AGENT_START_FAILED")) {
				t.Fatalf("events.jsonl has no start failure: %s %v", events, err)
			}
			if tt.noLogFile {
				return
			}
			log, err := os.ReadFile(filepath.Join(dir, "bridge.log"))
			if err != nil || !bytes.Contains(log, []byte(`"msg":"start failed"`)) {
				t.Fatalf("bridge.log %s %v", log, err)
			}
			if !tt.block {
				w.Close()
				<-drained
				if !bytes.Equal(log, stderr.Bytes()) {
					t.Fatalf("stderr %q differs from bridge.log %q", stderr.String(), log)
				}
			}
		})
	}
}
