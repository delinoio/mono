// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// envGrowStandIn makes the test binary act as a long-running grow command:
// it writes its process ID to the file that the variable names and sleeps.
const envGrowStandIn = "OWNSAND_GUEST_TEST_GROW_STAND_IN"

// TestGrowStandIn is the grow command that TestGrowSystemDiskKillsTheCommandWhenCancelled
// starts. Without envGrowStandIn it does nothing.
func TestGrowStandIn(t *testing.T) {
	path := os.Getenv(envGrowStandIn)
	if path == "" {
		t.Skip("runs only as the stand-in of the grow command")
	}
	if err := os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Minute)
}

func TestGrowSystemDiskKillsTheCommandWhenCancelled(t *testing.T) {
	pidFile := t.TempDir() + `\pid`
	t.Setenv(envGrowStandIn, pidFile)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		growSystemDiskWith(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), os.Args[0], "-test.run=^TestGrowStandIn$")
	}()
	var pid uint32
	deadline := time.Now().Add(30 * time.Second)
	for pid == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the stand-in command did not start")
		}
		if b, err := os.ReadFile(pidFile); err == nil {
			if n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 32); err == nil {
				pid = uint32(n)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		t.Fatalf("the stand-in command is not running: %v", err)
	}
	defer windows.CloseHandle(h)
	select {
	case <-returned:
		t.Fatal("the grow returned before the cancellation")
	case <-time.After(200 * time.Millisecond):
	}
	cancel()
	select {
	case <-returned:
	case <-time.After(growCommandWaitDelay + 10*time.Second):
		t.Fatal("the grow did not return after the cancellation")
	}
	// The process has ended when growSystemDiskWith returns.
	ev, err := windows.WaitForSingleObject(h, 0)
	if err := requireProcessEnded(ev, err); err != nil {
		t.Fatal(err)
	}
}

// requireProcessEnded interprets the result of a zero-timeout
// WaitForSingleObject on a process handle: it returns nil only when the
// process has ended. A wait error is reported as such, because
// WaitForSingleObject then returns WAIT_FAILED and the status says nothing
// about the process; only WAIT_TIMEOUT means that the process still runs.
func requireProcessEnded(ev uint32, err error) error {
	if err != nil {
		return fmt.Errorf("WaitForSingleObject on the stand-in command failed (event %#x): %w", ev, err)
	}
	switch ev {
	case windows.WAIT_OBJECT_0:
		return nil
	case uint32(windows.WAIT_TIMEOUT):
		return errors.New("the stand-in command still runs after the grow returned")
	default:
		return fmt.Errorf("WaitForSingleObject on the stand-in command returned unexpected status %d", ev)
	}
}

func TestRequireProcessEnded(t *testing.T) {
	tests := []struct {
		name    string
		ev      uint32
		err     error
		wantErr []string
	}{
		{name: "wait error", ev: windows.WAIT_FAILED, err: windows.ERROR_INVALID_HANDLE, wantErr: []string{"WaitForSingleObject", windows.ERROR_INVALID_HANDLE.Error()}},
		{name: "still running", ev: uint32(windows.WAIT_TIMEOUT), wantErr: []string{"still runs"}},
		{name: "abandoned", ev: windows.WAIT_ABANDONED, wantErr: []string{"unexpected status", strconv.Itoa(windows.WAIT_ABANDONED)}},
		{name: "ended", ev: windows.WAIT_OBJECT_0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := requireProcessEnded(tc.ev, tc.err)
			if len(tc.wantErr) == 0 {
				if err != nil {
					t.Fatalf("requireProcessEnded = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("requireProcessEnded = nil, want an error containing %q", tc.wantErr)
			}
			for _, part := range tc.wantErr {
				if !strings.Contains(err.Error(), part) {
					t.Fatalf("requireProcessEnded = %q, want it to contain %q", err, part)
				}
			}
		})
	}
}
