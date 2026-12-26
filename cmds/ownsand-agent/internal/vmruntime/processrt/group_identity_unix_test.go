// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"slices"
	"syscall"
	"testing"
)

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
func TestSignalSandboxGroupsVerifiesGroupIdentity(t *testing.T) {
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
func TestPendingWorkerIgnoresReusedGroupID(t *testing.T) {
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
