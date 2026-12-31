// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"errors"
	"slices"
	"syscall"
	"testing"
)

func TestKillDescendantsDiscardsGroupsWhenSupervisorExitsDuringListing(t *testing.T) { //nolint:paralleltest // Not parallel: replaces getProcessGroup.
	host := useHostModel(t)
	host.startWorkers()
	v := &vm{helper: helperProcess{pid: modelHelper}, exited: make(chan struct{}), completed: make(chan struct{})}
	v.listProcesses = func(ctx context.Context) ([]process, error) {
		// The listing now shows a different sandbox with the recycled IDs.
		v.settle(helperExitUnconfirmed, nil)
		return host.list(ctx)
	}
	if err := (&Runtime{}).killDescendants(t.Context(), v); !errors.Is(err, errHelperExitUnconfirmed) {
		t.Errorf("killDescendants = %v; want unconfirmed exit", err)
	}
	if len(host.signaled) != 0 {
		t.Errorf("signaled recycled groups %v", host.signaled)
	}
}

// hostModel is a synthetic process table. It backs the listing, the group and
// session lookups and the signals, so that no real process is signaled.
type hostModel struct {
	procs    []process
	sessions map[int]int
	signaled []int
}

func useHostModel(t *testing.T) *hostModel {
	t.Helper()
	h := &hostModel{sessions: map[int]int{}}
	previousGroup, previousSession, previousSend := getProcessGroup, getProcessSession, sendSignal
	t.Cleanup(func() { getProcessGroup, getProcessSession, sendSignal = previousGroup, previousSession, previousSend })
	getProcessGroup = func(pid int) (int, error) {
		for _, p := range h.procs {
			if p.pid == pid {
				return p.pgid, nil
			}
		}
		return 0, syscall.ESRCH
	}
	getProcessSession = func(pid int) (int, error) {
		if sid, ok := h.sessions[pid]; ok {
			return sid, nil
		}
		return 0, syscall.ESRCH
	}
	sendSignal = func(pid int, _ syscall.Signal) error {
		h.signaled = append(h.signaled, -pid)
		return nil
	}
	return h
}

func (h *hostModel) list(context.Context) ([]process, error) { return slices.Clone(h.procs), nil }

// The helper and the workers use IDs that no other test relies on. The shell is
// a child of the helper, and the worker group is the group of its own child.
const (
	modelHelper      = 900000
	modelShell       = 900001
	modelWorker      = 900002
	modelWorkerGroup = 900002
)

func (h *hostModel) startWorkers() {
	h.procs = []process{
		{pid: modelHelper, ppid: 1, pgid: modelHelper},
		{pid: modelShell, ppid: modelHelper, pgid: modelShell},
		{pid: modelWorker, ppid: modelShell, pgid: modelWorkerGroup},
	}
	h.sessions = map[int]int{modelHelper: modelHelper, modelShell: modelHelper, modelWorker: modelHelper}
}

// A lifecycle signal after the discovery reaches a worker group only while the
// group ID still names a group of the sandbox.
func TestSignalSandboxGroupsVerifiesGroupIdentity(t *testing.T) { //nolint:paralleltest // Not parallel: replaces getProcessGroup.
	cases := []struct {
		name   string
		change func(h *hostModel)
		want   []int
	}{
		{name: "original groups", change: func(*hostModel) {}, want: []int{modelShell, modelWorkerGroup}},
		{name: "exited worker group", change: func(h *hostModel) {
			h.procs = h.procs[:2]
		}, want: []int{modelShell}},
		{name: "reused by an unrelated group", change: func(h *hostModel) {
			h.procs[2] = process{pid: modelWorker, ppid: 1, pgid: modelWorkerGroup}
			h.sessions[modelWorker] = modelWorker
		}, want: []int{modelShell}},
		{name: "orphaned in the helper session", change: func(h *hostModel) {
			h.procs[2].ppid = 1
		}, want: []int{modelShell, modelWorkerGroup}},
		{name: "new session below the helper", change: func(h *hostModel) {
			h.sessions[modelWorker] = modelWorker
		}, want: []int{modelShell, modelWorkerGroup}},
		{name: "hidden member of the helper session", change: func(h *hostModel) {
			h.procs[2] = process{pid: modelWorker, ppid: -1, pgid: modelWorkerGroup, unreadable: true}
		}, want: []int{modelShell, modelWorkerGroup}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := useHostModel(t)
			h.startWorkers()
			groups, err := descendantGroups(t.Context(), modelHelper, h.list)
			if err != nil || !slices.Equal(groups, []int{modelShell, modelWorkerGroup}) {
				t.Fatalf("descendantGroups = %v, %v", groups, err)
			}
			tc.change(h)
			rt := &Runtime{}
			v := &vm{helper: helperProcess{pid: modelHelper}, listProcesses: h.list}
			if err := rt.signalGroups(t.Context(), v, groups, sigKill); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(h.signaled, tc.want) {
				t.Fatalf("signaled groups = %v, want %v", h.signaled, tc.want)
			}
		})
	}
}

// The stop confirmation does not wait for, or stop again, an unrelated group
// that took over the ID of an exited worker group.
func TestPendingWorkerIgnoresReusedGroupID(t *testing.T) { //nolint:paralleltest // Not parallel: replaces getProcessGroup.
	h := useHostModel(t)
	h.procs = []process{{pid: modelWorker, ppid: 1, pgid: modelWorkerGroup}}
	h.sessions = map[int]int{modelWorker: modelWorker}
	v := &vm{
		helper:               helperProcess{pid: modelHelper},
		listProcesses:        h.list,
		observeWorkerStopped: func(context.Context, int) (bool, error) { return false, nil },
	}
	worker, err := v.pendingWorker(t.Context(), map[int]bool{modelWorkerGroup: true})
	if err != nil || worker != (process{}) || len(h.signaled) != 0 {
		t.Fatalf("pendingWorker = %v, %v with signals %v; want no worker and no signal", worker, err, h.signaled)
	}
}

// The hidden shell is an unreadable parent in the session of the helper. Its
// worker started a session of its own, so only the recovered ancestry shows
// that the worker belongs to the sandbox.
const modelHiddenShell = 900003

func (h *hostModel) startWorkerBehindHiddenParent(shellSession int) {
	h.procs = []process{
		{pid: modelHelper, ppid: 1, pgid: modelHelper},
		{pid: modelHiddenShell, ppid: -1, pgid: modelHelper, unreadable: true},
		{pid: modelWorker, ppid: modelHiddenShell, pgid: modelWorkerGroup},
	}
	h.sessions = map[int]int{modelHelper: modelHelper, modelHiddenShell: shellSession, modelWorker: modelWorker}
}

// Cleanup signals a worker in a session of its own when the session of the
// helper confirms its unreadable parent, and it leaves the worker of an
// unrelated parent alone.
func TestSignalSandboxGroupsReachesWorkerBehindHiddenParent(t *testing.T) { //nolint:paralleltest // Not parallel: replaces getProcessGroup.
	cases := []struct {
		name         string
		shellSession int
		wantGroups   []int
		wantSignaled []int
	}{
		{name: "parent in the helper session", shellSession: modelHelper, wantGroups: []int{modelWorkerGroup}, wantSignaled: []int{modelWorkerGroup}},
		{name: "unrelated parent", shellSession: modelHiddenShell, wantGroups: nil, wantSignaled: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := useHostModel(t)
			h.startWorkerBehindHiddenParent(tc.shellSession)
			groups, err := descendantGroups(t.Context(), modelHelper, h.list)
			if !slices.Equal(groups, tc.wantGroups) {
				t.Fatalf("descendantGroups groups = %v, want %v", groups, tc.wantGroups)
			}
			if (err != nil) != (tc.shellSession == modelHelper) {
				t.Fatalf("descendantGroups error = %v; the inventory is incomplete only behind a parent of the helper session", err)
			}
			// A caller that is given the worker group by an earlier listing
			// must also not signal the group of an unrelated parent.
			signal := []int{modelWorkerGroup}
			rt := &Runtime{}
			v := &vm{helper: helperProcess{pid: modelHelper}, listProcesses: h.list}
			if err := rt.signalGroups(t.Context(), v, signal, sigKill); err != nil && tc.wantSignaled != nil {
				t.Fatal(err)
			}
			if !slices.Equal(h.signaled, tc.wantSignaled) {
				t.Fatalf("signaled groups = %v, want %v", h.signaled, tc.wantSignaled)
			}
		})
	}
}

const modelLeaver = 900004

// A stopped leader of a worker group proves that the group belongs to the
// sandbox. Another member of the group that was reparented to another process
// and has no ancestry to the helper still has to stop.
func TestPendingWorkerChecksEveryMemberOfOwnedGroup(t *testing.T) { //nolint:paralleltest // Not parallel: replaces getProcessGroup.
	setup := func(t *testing.T) (*hostModel, *vm, map[int]bool) {
		h := useHostModel(t)
		h.procs = []process{
			{pid: modelHelper, ppid: 1, pgid: modelHelper},
			{pid: modelWorker, ppid: modelHelper, pgid: modelWorkerGroup},
			{pid: modelLeaver, ppid: 1, pgid: modelWorkerGroup},
		}
		h.sessions = map[int]int{modelHelper: modelHelper, modelWorker: modelWorker, modelLeaver: modelWorker}
		running := map[int]bool{modelLeaver: true}
		v := &vm{
			helper:        helperProcess{pid: modelHelper},
			listProcesses: h.list,
			observeWorkerStopped: func(_ context.Context, pid int) (bool, error) {
				return !running[pid], nil
			},
		}
		return h, v, running
	}
	t.Run("pending until every member stops", func(t *testing.T) {
		h, v, running := setup(t)
		groups := map[int]bool{modelWorkerGroup: true}
		worker, err := v.pendingWorker(t.Context(), groups)
		if err != nil || worker.pid != modelLeaver {
			t.Fatalf("pendingWorker = %v, %v; want the running member PID %d", worker, err, modelLeaver)
		}
		if !slices.Equal(h.signaled, []int{modelWorkerGroup}) {
			t.Fatalf("stop signals = %v, want one for group %d", h.signaled, modelWorkerGroup)
		}
		delete(running, modelLeaver)
		worker, err = v.pendingWorker(t.Context(), groups)
		if err != nil || worker != (process{}) {
			t.Fatalf("pendingWorker after the member stopped = %v, %v; want none", worker, err)
		}
	})
	t.Run("group reused by an unrelated group", func(t *testing.T) {
		h, v, _ := setup(t)
		// The sandbox member of the group ended, and only the unrelated
		// process holds the group ID now.
		h.procs = []process{{pid: modelLeaver, ppid: 1, pgid: modelWorkerGroup}}
		worker, err := v.pendingWorker(t.Context(), map[int]bool{modelWorkerGroup: true})
		if err != nil || worker != (process{}) || len(h.signaled) != 0 {
			t.Fatalf("pendingWorker = %v, %v with signals %v; want no worker and no signal", worker, err, h.signaled)
		}
	})
}
