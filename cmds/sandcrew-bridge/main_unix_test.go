// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package main

import (
	"bytes"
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

func TestMain(m *testing.M) {
	if os.Getenv(envReexecMain) == "1" {
		main()
		return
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
