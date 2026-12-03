// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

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
