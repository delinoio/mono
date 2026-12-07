// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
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

func TestListProcProcessesUnreadableEntry(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read every stat file, so permission errors cannot occur")
	}
	dir := t.TempDir()
	for name, data := range map[string]string{
		"12": "12 (a) S 1 5 1 0\n",
		"34": "34 (b) S 1 6 1 0\n",
		"56": "56 (c) S 1 7 1 0\n",
	} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, "stat"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hidden := filepath.Join(dir, "34", "stat")
	if err := os.Chmod(hidden, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(hidden); !errors.Is(err, os.ErrPermission) {
		t.Skipf("stat file is still readable (%v); permission errors cannot be simulated", err)
	}
	got, err := listProcProcesses(t.Context(), dir)
	if err != nil {
		t.Fatalf("listProcProcesses with an unreadable entry: %v", err)
	}
	slices.SortFunc(got, func(a, b process) int { return a.pid - b.pid })
	want := []process{
		{pid: 12, ppid: 1, pgid: 5},
		{pid: 34, ppid: -1, pgid: -1, unreadable: true},
		{pid: 56, ppid: 1, pgid: 7},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("listProcProcesses = %v; want %v", got, want)
	}
}

// fixtureWorkerGroup picks the process group of the synthetic worker in
// TestUnreadableProcessHandling: 700, or 701 when the caller already runs in
// group 700. The result differs from the caller group, from the helper PID 600
// and from the groups 0 and 1.
func fixtureWorkerGroup(callerGroup int) int {
	if callerGroup == 700 {
		return 701
	}
	return 700
}

func TestFixtureWorkerGroupAvoidsReservedGroups(t *testing.T) {
	t.Parallel()
	for _, callerGroup := range []int{0, 1, 600, 700, 701, 4242} {
		group := fixtureWorkerGroup(callerGroup)
		if group == callerGroup || group == 600 || group == 0 || group == 1 {
			t.Errorf("fixtureWorkerGroup(%d) = %d; collides with a reserved group", callerGroup, group)
		}
	}
	if got := fixtureWorkerGroup(700); got != 701 {
		t.Errorf("fixtureWorkerGroup(700) = %d; want 701", got)
	}
	if got := fixtureWorkerGroup(701); got != 700 {
		t.Errorf("fixtureWorkerGroup(701) = %d; want 700", got)
	}
}

func TestUnreadableProcessHandling(t *testing.T) {
	self := os.Getpid()
	selfGroup, err := syscall.Getpgid(self)
	if err != nil {
		t.Fatal(err)
	}
	unrelated := process{pid: 999999, ppid: -1, pgid: -1, unreadable: true}
	// descendantGroups excludes the caller's own group, so the readable
	// worker must not share it.
	workerGroup := fixtureWorkerGroup(selfGroup)
	readable := process{pid: workerGroup, ppid: 600, pgid: workerGroup}

	// An unrelated unreadable process does not fail the discovery.
	groups, err := descendantGroups(t.Context(), 600, func(context.Context) ([]process, error) {
		return []process{unrelated, readable}, nil
	})
	if err != nil || !slices.Equal(groups, []int{workerGroup}) {
		t.Fatalf("descendantGroups = %v, %v; want [%d], nil", groups, err, workerGroup)
	}
	// An unreadable helper PID is an error, never an incomplete inventory.
	groups, err = descendantGroups(t.Context(), 600, func(context.Context) ([]process, error) {
		return []process{{pid: 600, ppid: -1, pgid: -1, unreadable: true}, readable}, nil
	})
	if err == nil || groups != nil || !strings.Contains(err.Error(), "PID 600") {
		t.Fatalf("descendantGroups with unreadable helper = %v, %v; want an error naming PID 600", groups, err)
	}

	v := &vm{listProcesses: func(context.Context) ([]process, error) {
		return []process{unrelated, {pid: self, ppid: -1, pgid: -1, unreadable: true}}, nil
	}}
	// The unreadable process is outside the tracked groups: it is skipped.
	if worker, err := v.pendingWorker(t.Context(), map[int]bool{selfGroup + 1: true}); err != nil || worker != (process{}) {
		t.Fatalf("pendingWorker with an unrelated unreadable PID = %v, %v; want no worker, nil", worker, err)
	}
	// The unreadable process belongs to a tracked group: it is an error.
	_, err = v.pendingWorker(t.Context(), map[int]bool{selfGroup: true})
	if err == nil || !strings.Contains(err.Error(), "PID "+strconv.Itoa(self)) {
		t.Fatalf("pendingWorker with an unreadable tracked worker = %v; want an error naming PID %d", err, self)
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
