// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestWaitInitHelperReleasesPidfd(t *testing.T) {
	const subprocess = "OWNSAND_GUEST_TEST_INIT_PIDFD"
	if os.Getenv(subprocess) != "1" {
		// Wait4(-1) must run outside the main test process so it cannot
		// reap children started by other tests.
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWaitInitHelperReleasesPidfd$", "-test.v")
		cmd.Env = append(os.Environ(), subprocess+"=1", "GOGC=off", "GOMEMLIMIT=off")
		out, err := cmd.CombinedOutput()
		t.Logf("wait subprocess output:\n%s", out)
		if err != nil {
			t.Fatalf("wait subprocess: %v", err)
		}
		if strings.Contains(string(out), "--- SKIP: TestWaitInitHelperReleasesPidfd") {
			t.Skip("Go process handles do not use pidfds in this environment")
		}
		return
	}

	baseline := countInitTestPidfds(t)
	// FindProcess uses the Go runtime's pidfd support check.
	probe, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	supported := countInitTestPidfds(t) > baseline
	if err := probe.Release(); err != nil {
		t.Fatal(err)
	}
	if !supported {
		t.Skip("Go process handles do not use pidfds in this environment")
	}

	for cycle := range 4 {
		cmd := exec.Command("/bin/true")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		pid := cmd.Process.Pid
		if got := countInitTestPidfds(t); got != baseline+1 {
			t.Fatalf("cycle %d: after start got %d pidfds, want %d", cycle, got, baseline+1)
		}
		if cycle == 3 {
			// Reap the child first to exercise the wait-error exit.
			if _, err := syscall.Wait4(pid, nil, 0, nil); err != nil {
				t.Fatal(err)
			}
		}
		waitInitHelper(cmd.Process)
		if got := countInitTestPidfds(t); got != baseline {
			t.Fatalf("cycle %d: after wait got %d pidfds, want %d", cycle, got, baseline)
		}
		if _, err := syscall.Wait4(pid, nil, syscall.WNOHANG, nil); !errors.Is(err, syscall.ECHILD) {
			t.Fatalf("cycle %d: wait after reap got %v, want ECHILD", cycle, err)
		}
	}
}

func countInitTestPidfds(t *testing.T) int {
	t.Helper()
	const fdDir = "/proc/self/fd"
	entries, err := os.ReadDir(fdDir)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		target, err := os.Readlink(filepath.Join(fdDir, entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if target == "anon_inode:[pidfd]" {
			count++
		}
	}
	return count
}

func TestWriteResolvConf(t *testing.T) {
	t.Parallel()
	const pnp = "domain example\nnameserver 10.0.0.1\nbootserver 10.0.0.2\nnameserver 10.0.0.3\n"
	tests := []struct {
		name     string
		pnp      string
		writeErr error
		wantData string
		wantDiag string
	}{
		{name: "success", pnp: pnp, wantData: "nameserver 10.0.0.1\nnameserver 10.0.0.3\n"},
		{name: "write failure", pnp: pnp, writeErr: errors.New("read-only file system"), wantData: "nameserver 10.0.0.1\nnameserver 10.0.0.3\n", wantDiag: "ownsand-guest init: write /etc/resolv.conf: read-only file system\n"},
		{name: "no nameserver entries", pnp: "domain example\nbootserver 10.0.0.2\n", writeErr: errors.New("must not be called")},
		{name: "empty", pnp: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var calls int
			var gotName, gotData string
			var diag strings.Builder
			writeResolvConf([]byte(tt.pnp), func(name string, data []byte, _ os.FileMode) error {
				calls++
				gotName, gotData = name, string(data)
				return tt.writeErr
			}, &diag)
			if tt.wantData == "" {
				if calls != 0 {
					t.Fatalf("write called %d times, want 0", calls)
				}
			} else if calls != 1 || gotName != "/etc/resolv.conf" || gotData != tt.wantData {
				t.Fatalf("write = %d calls, %q, %q; want 1 call, /etc/resolv.conf, %q", calls, gotName, gotData, tt.wantData)
			}
			if diag.String() != tt.wantDiag {
				t.Fatalf("diagnostic = %q, want %q", diag.String(), tt.wantDiag)
			}
		})
	}
}

const envInitSupervisorFixture = "OWNSAND_GUEST_TEST_INIT_SUPERVISOR"

// TestInitChildCommandSurvivesExecutableMove runs a copy of the test binary as
// a fixture supervisor. The supervisor moves its own executable away and then
// starts the init child twice, like the restart loop of runInit does.
func TestInitChildCommandSurvivesExecutableMove(t *testing.T) {
	t.Parallel()

	if dir := os.Getenv(envInitSupervisorFixture); dir != "" {
		runInitSupervisorFixture(t, dir)
		return
	}

	dir := t.TempDir()
	src, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatalf("read the test binary: %v", err)
	}
	copyPath := filepath.Join(dir, "supervisor")
	if err := os.WriteFile(copyPath, src, 0o755); err != nil {
		t.Fatalf("write the supervisor copy: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, copyPath, "-test.run=^TestInitChildCommandSurvivesExecutableMove$", "-test.v")
	cmd.Env = append(os.Environ(), envInitSupervisorFixture+"="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("supervisor fixture failed: %v\n%s", err, out)
	}
	if got := strings.Count(string(out), "init-child-ran"); got != 2 {
		t.Fatalf("init child ran %d times, want 2\n%s", got, out)
	}
}

func runInitSupervisorFixture(t *testing.T, dir string) {
	if os.Getenv(envInitChild) != "" {
		// The child of the fixture: report that it ran and exit.
		os.Stdout.WriteString("init-child-ran\n")
		return
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve the executable: %v", err)
	}
	if err := os.Rename(self, filepath.Join(dir, "moved")); err != nil {
		t.Fatalf("move the running executable: %v", err)
	}
	for i := 0; i < 2; i++ {
		cmd := initChildCommand([]string{"-test.run=^TestInitChildCommandSurvivesExecutableMove$", "-test.v"})
		if err := cmd.Run(); err != nil {
			t.Fatalf("start %d after the move: %v", i, err)
		}
	}
}
