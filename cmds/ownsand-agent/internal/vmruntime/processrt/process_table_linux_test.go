// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestListProcProcesses(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"12", "23", "self", "sys"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	stat := filepath.Join(dir, "12", "stat")
	if err := os.WriteFile(stat, []byte("12 (name ) with (spaces) S 1 5 1 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// PID 23 exited before stat could be read. Non-PID directories are skipped.
	got, err := listProcProcesses(t.Context(), dir)
	want := []process{{pid: 12, ppid: 1, pgid: 5}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("listProcProcesses = %v, %v; want %v", got, err, want)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := listProcProcesses(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled listProcProcesses = %v, want context.Canceled", err)
	}
	for _, data := range []string{"12 missing command name", "12 (name) S", "12 (name) S x 5", "12 (name) S 1 x"} {
		if err := os.WriteFile(stat, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := listProcProcesses(t.Context(), dir); got != nil || err == nil || !strings.Contains(err.Error(), "PID 12") {
			t.Fatalf("listProcProcesses with stat %q = %v, %v; want an error naming PID 12", data, got, err)
		}
	}
}

func TestProcessPauseWithoutPS(t *testing.T) {
	rt, mgr := newPauseManager(t)
	target := createManagedSandbox(t, rt, mgr)
	shell, child, assertProgress := startProgressWorker(t, target)
	t.Setenv("PATH", t.TempDir())

	if err := rt.Pause(t.Context(), target); err != nil {
		t.Fatalf("Pause without ps: %v", err)
	}
	for _, pid := range []int{target.helper.pid, shell, child} {
		if stopped, err := procThreadsStopped(t.Context(), pid); err != nil || !stopped {
			t.Fatalf("PID %d stopped = %t, %v; want true", pid, stopped, err)
		}
	}
	if err := rt.Resume(t.Context(), target); err != nil {
		t.Fatalf("Resume without ps: %v", err)
	}
	assertProgress()
}
