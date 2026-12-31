// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// listProcProcesses reads the process table of a directory that has the layout
// of /proc, without the visibility checks that listProcesses applies to the
// real one.
func listProcProcesses(ctx context.Context, procDir string) ([]process, error) {
	proc, err := os.Open(procDir)
	if err != nil {
		return nil, fmt.Errorf("open process directory: %w", err)
	}
	defer proc.Close()
	return readProcProcesses(ctx, proc)
}

func TestListProcProcesses(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

func TestUnreadableProcessHandling(t *testing.T) {
	t.Parallel()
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

// stubProcessGroups replaces the process group lookup with a table. A PID
// that is missing from the table reports ESRCH, and a PID in failures
// reports its error. The lookup is restored when the test ends.
func stubProcessGroups(t *testing.T, groups map[int]int, failures map[int]error) {
	t.Helper()
	previous := getProcessGroup
	t.Cleanup(func() { getProcessGroup = previous })
	getProcessGroup = func(pid int) (int, error) {
		if err, ok := failures[pid]; ok {
			return 0, err
		}
		if pgid, ok := groups[pid]; ok {
			return pgid, nil
		}
		return 0, syscall.ESRCH
	}
}

// TestUnreadableEntryClassification checks that the enumeration and both
// confirmation scans classify an unreadable entry in the same way, with
// synthetic inventories and no real processes.
func TestUnreadableEntryClassification(t *testing.T) { //nolint:paralleltest // Not parallel: replaces getProcessGroup.
	const (
		helperPID   = 600
		workerPID   = 4100
		workerGroup = 4100
		hiddenPID   = 4200
		otherGroup  = 5500
	)
	selfGroup, err := syscall.Getpgid(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if selfGroup == workerGroup {
		t.Skipf("the test runs in the synthetic worker group %d", workerGroup)
	}
	worker := process{pid: workerPID, ppid: helperPID, pgid: workerGroup}
	hidden := process{pid: hiddenPID, ppid: -1, pgid: -1, unreadable: true}
	lookupFailure := errors.New("synthetic lookup failure")

	cases := []struct {
		name     string
		groups   map[int]int
		failures map[int]error
		// wantErr is a fragment of the expected error, or empty for success.
		wantErr string
		// wantIs is an error that the result must wrap, or nil.
		wantIs error
	}{
		{name: "tracked member", groups: map[int]int{hiddenPID: workerGroup},
			wantErr: "worker PID 4200 in group 4100 are unreadable"},
		{name: "unrelated process", groups: map[int]int{hiddenPID: otherGroup}},
		{name: "vanished process"},
		{name: "unexpected lookup error", failures: map[int]error{hiddenPID: lookupFailure},
			wantErr: "unreadable PID 4200", wantIs: lookupFailure},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubProcessGroups(t, tc.groups, tc.failures)
			check := func(scan string, err error) {
				t.Helper()
				switch {
				case tc.wantErr == "" && err != nil:
					t.Errorf("%s = %v; want nil", scan, err)
				case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
					t.Errorf("%s = %v; want an error containing %q", scan, err, tc.wantErr)
				case tc.wantIs != nil && !errors.Is(err, tc.wantIs):
					t.Errorf("%s = %v; want an error that wraps %v", scan, err, tc.wantIs)
				}
			}

			// Enumeration: the discovered group of the readable worker is
			// tracked, so an unreadable member of it fails the discovery.
			groups, err := descendantGroups(t.Context(), helperPID, func(context.Context) ([]process, error) {
				return []process{worker, hidden}, nil
			})
			check("descendantGroups", err)
			if err == nil && !slices.Equal(groups, []int{workerGroup}) {
				t.Errorf("descendantGroups = %v; want [%d]", groups, workerGroup)
			}

			// First scan: the unreadable entry precedes the readable worker.
			v := &vm{
				helper:               helperProcess{pid: helperPID},
				listProcesses:        func(context.Context) ([]process, error) { return []process{hidden, worker}, nil },
				observeWorkerStopped: func(context.Context, int) (bool, error) { return true, nil },
			}
			tracked := map[int]bool{workerGroup: true}
			stubbed := getProcessGroup
			getProcessGroup = func(pid int) (int, error) {
				if pid == workerPID {
					return workerGroup, nil
				}
				return stubbed(pid)
			}
			_, err = v.pendingWorker(t.Context(), tracked)
			check("pendingWorker first scan", err)

			// Final scan: the entry is readable at the first listing and
			// unreadable at the second one.
			lists := 0
			v.listProcesses = func(context.Context) ([]process, error) {
				lists++
				if lists == 1 {
					return []process{worker}, nil
				}
				return []process{worker, hidden}, nil
			}
			pending, err2 := v.pendingWorker(t.Context(), tracked)
			check("pendingWorker final scan", err2)
			if err2 == nil && pending != (process{}) {
				t.Errorf("pendingWorker final scan reported worker %v; want none", pending)
			}
		})
	}
}

// stubProcessSessions replaces the session lookup with a table. A PID that is
// missing from the table reports ESRCH, and a PID in failures reports its
// error. The lookup is restored when the test ends.
func stubProcessSessions(t *testing.T, sessions map[int]int, failures map[int]error) {
	t.Helper()
	previous := getProcessSession
	t.Cleanup(func() { getProcessSession = previous })
	getProcessSession = func(pid int) (int, error) {
		if err, ok := failures[pid]; ok {
			return 0, err
		}
		if sid, ok := sessions[pid]; ok {
			return sid, nil
		}
		return 0, syscall.ESRCH
	}
}

// TestDescendantGroupsUnreadableParent checks the enumeration when the only
// parent link between the helper and a readable worker is an unreadable
// entry, with synthetic inventories and no real processes.
func TestDescendantGroupsUnreadableParent(t *testing.T) { //nolint:paralleltest // Not parallel: replaces getProcessGroup.
	const (
		helperPID   = 600
		middlePID   = 4100
		workerPID   = 4200
		workerGroup = 4200
		deepPID     = 4300
		deepGroup   = 4300
		strayPID    = 7000
		otherSID    = 1
	)
	selfGroup, err := syscall.Getpgid(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if selfGroup == workerGroup || selfGroup == deepGroup {
		t.Skipf("the test runs in a synthetic worker group %d", selfGroup)
	}
	middleGroup := fixtureWorkerGroup(selfGroup)
	if middleGroup == workerGroup || middleGroup == deepGroup {
		t.Skipf("the synthetic groups collide with %d", middleGroup)
	}
	readableMiddle := process{pid: middlePID, ppid: helperPID, pgid: middleGroup}
	hiddenMiddle := process{pid: middlePID, ppid: -1, pgid: -1, unreadable: true}
	worker := process{pid: workerPID, ppid: middlePID, pgid: workerGroup}
	deep := process{pid: deepPID, ppid: workerPID, pgid: deepGroup}
	strayHidden := process{pid: strayPID, ppid: -1, pgid: -1, unreadable: true}
	lookupFailure := errors.New("synthetic lookup failure")

	cases := []struct {
		name     string
		procs    []process
		sessions map[int]int
		failures map[int]error
		// wantGroups is the expected result, also when wantErr is set.
		wantGroups []int
		// wantErr is a fragment of the expected error, or empty for success.
		wantErr string
		// wantIs is an error that the result must wrap, or nil.
		wantIs error
	}{
		{
			name:       "readable parent",
			procs:      []process{readableMiddle, worker, deep},
			wantGroups: []int{middleGroup, workerGroup, deepGroup},
		},
		{
			name:       "unreadable parent in the helper session",
			procs:      []process{hiddenMiddle, worker, deep},
			sessions:   map[int]int{middlePID: helperPID},
			wantGroups: []int{workerGroup, deepGroup},
			wantErr:    "inventory is incomplete: process details of PID 4100, the parent of worker PID 4200, are unreadable",
		},
		{
			name:       "unreadable parent in another session",
			procs:      []process{hiddenMiddle, worker},
			sessions:   map[int]int{middlePID: otherSID},
			wantGroups: []int{},
		},
		{
			name:       "unreadable parent that vanished",
			procs:      []process{hiddenMiddle, worker},
			wantGroups: []int{},
		},
		{
			name:       "unexpected session lookup error",
			procs:      []process{hiddenMiddle, worker},
			failures:   map[int]error{middlePID: lookupFailure},
			wantGroups: []int{},
			wantErr:    "inventory is incomplete: process details of PID 4100",
			wantIs:     lookupFailure,
		},
		{
			name:       "unrelated unreadable entry beside a readable worker",
			procs:      []process{readableMiddle, worker, strayHidden},
			wantGroups: []int{middleGroup, workerGroup},
		},
		{
			name:       "unrelated unreadable entry with a worker behind it in the helper session",
			procs:      []process{readableMiddle, worker, strayHidden, {pid: 7100, ppid: strayPID, pgid: 7100}},
			sessions:   map[int]int{strayPID: otherSID},
			wantGroups: []int{middleGroup, workerGroup},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// No synthetic PID is a real process for the group lookup.
			stubProcessGroups(t, nil, nil)
			stubProcessSessions(t, tc.sessions, tc.failures)
			groups, err := descendantGroups(t.Context(), helperPID, func(context.Context) ([]process, error) {
				return tc.procs, nil
			})
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("descendantGroups error = %v; want nil", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Errorf("descendantGroups error = %v; want an error containing %q", err, tc.wantErr)
			case tc.wantIs != nil && !errors.Is(err, tc.wantIs):
				t.Errorf("descendantGroups error = %v; want an error that wraps %v", err, tc.wantIs)
			}
			if !slices.Equal(groups, tc.wantGroups) {
				t.Errorf("descendantGroups groups = %v; want %v", groups, tc.wantGroups)
			}
		})
	}
}

// TestPendingWorkerFinalScanConfirmsNewReadableMember keeps the success
// case of the final scan: a readable member that appears after the first
// listing is still confirmed.
func TestPendingWorkerFinalScanConfirmsNewReadableMember(t *testing.T) { //nolint:paralleltest // Not parallel: replaces getProcessGroup.
	const (
		group     = 4100
		helperPID = 600
	)
	stubProcessGroups(t, map[int]int{4100: group, 4101: group}, nil)
	lists := 0
	v := &vm{
		helper: helperProcess{pid: helperPID},
		listProcesses: func(context.Context) ([]process, error) {
			lists++
			first := process{pid: 4100, ppid: helperPID, pgid: group}
			if lists == 1 {
				return []process{first}, nil
			}
			return []process{first, {pid: 4101, ppid: 4100, pgid: group}}, nil
		},
		observeWorkerStopped: func(context.Context, int) (bool, error) { return true, nil },
	}
	worker, err := v.pendingWorker(t.Context(), map[int]bool{group: true})
	if err != nil || worker.pid != 4101 {
		t.Fatalf("pendingWorker = %v, %v; want the new member PID 4101", worker, err)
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
