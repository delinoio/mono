// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// TestWaitWorkersStoppedFollowsRegroupedWorker uses a synthetic process table:
// the listing shows the running worker of the helper in a group that the first
// enumeration did not return. The stop is confirmed only once it has stopped.
func TestWaitWorkersStoppedFollowsRegroupedWorker(t *testing.T) { //nolint:paralleltest // Not parallel: replaces getProcessGroup.
	// The PIDs are above the largest PID of Linux and macOS, so the signals to
	// these groups reach no real process.
	const (
		helper   = 1<<30 + 1
		worker   = helper + 1
		oldGroup = helper + 2
		newGroup = helper + 3
	)
	stubProcessGroups(t, map[int]int{helper: helper, worker: newGroup}, nil)
	stopped := false
	v := &vm{
		helper:         helperProcess{pid: helper},
		exited:         make(chan struct{}),
		completed:      make(chan struct{}),
		workerStopWait: 100 * time.Millisecond,
		listProcesses: func(context.Context) ([]process, error) {
			return []process{{pid: helper, ppid: 1, pgid: helper}, {pid: worker, ppid: helper, pgid: newGroup}}, nil
		},
		observeWorkerStopped: func(context.Context, int) (bool, error) { return stopped, nil },
	}

	groups, err := v.waitWorkersStopped(t.Context(), []int{oldGroup})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "in group 1073741828") {
		t.Fatalf("waitWorkersStopped with a running worker = %v, want a deadline error that names its group", err)
	}
	if want := []int{oldGroup, newGroup}; !slices.Equal(groups, want) {
		t.Errorf("tracked groups = %v, want %v", groups, want)
	}

	stopped = true
	if _, err := v.waitWorkersStopped(t.Context(), []int{oldGroup}); err != nil {
		t.Fatalf("waitWorkersStopped with a stopped worker = %v, want nil", err)
	}
}

// TestDeleteKillsWorkerMissingFromFirstListing checks that Delete kills a
// worker whose group the first enumeration did not return. The worker leads a
// session of its own, so only the walk below the helper can find it: the
// supervisor cleanup of the helper's session does not reach it.
func TestDeleteKillsWorkerMissingFromFirstListing(t *testing.T) {
	t.Parallel()
	rt := newRuntime(t)
	v := createSandbox(t, rt).(*vm)
	shell, sleeper := startWorkerCommand(t, v, "setsid sleep 300 & echo $! $$; wait")
	t.Cleanup(func() { _ = syscall.Kill(sleeper, syscall.SIGKILL) })
	deadline := time.Now().Add(10 * time.Second)
	for {
		sid, err := unix.Getsid(sleeper)
		if err == nil && sid == sleeper {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("worker %d did not start its session: sid %d, %v", sleeper, sid, err)
		}
		time.Sleep(stopPoll)
	}
	hideFirstListing(v, shell, sleeper)

	if err := rt.Delete(t.Context(), v.SandboxID()); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "worker after Delete", pid, "")
	}
}
