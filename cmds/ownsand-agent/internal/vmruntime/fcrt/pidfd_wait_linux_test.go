// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// openSleeper starts a process that stays alive until the test ends and
// returns its process file descriptor.
func openSleeper(t *testing.T) (*exec.Cmd, pidfd) {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	fd, err := unix.PidfdOpen(cmd.Process.Pid, 0)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, os.ErrPermission) {
		t.Skipf("pidfd_open unavailable: %v", err)
	}
	if err != nil {
		t.Fatalf("pidfd_open: %v", err)
	}
	f := pidfd(fd)
	t.Cleanup(f.close)
	return cmd, f
}

// A wait shorter than the millisecond resolution of poll still lasts for its
// whole duration and fails for a process that stays alive.
func TestPidfdWaitExitWaitsForTheWholeDeadline(t *testing.T) {
	t.Parallel()
	_, f := openSleeper(t)
	for _, d := range []time.Duration{900 * time.Microsecond, 2500 * time.Microsecond} {
		start := time.Now()
		if f.waitExit(d) {
			t.Fatalf("waitExit(%s) reported the exit of a live process", d)
		}
		if elapsed := time.Since(start); elapsed < d {
			t.Fatalf("waitExit(%s) gave up after %s", d, elapsed)
		}
	}
}

// A poll that times out before the deadline is not the end of the wait: the
// exit that happens afterwards is still observed.
func TestPidfdWaitExitSeesExitAfterAnEarlyPollTimeout(t *testing.T) {
	t.Parallel()
	cmd, f := openSleeper(t)
	calls := 0
	poll := func(fds []unix.PollFd, millis int) (int, error) {
		calls++
		if calls == 1 {
			// The poll returns early, with the process still alive.
			return 0, nil
		}
		if err := cmd.Process.Kill(); err != nil {
			t.Errorf("kill: %v", err)
		}
		// A signal to the test process, such as a preemption signal of the Go
		// runtime, ends poll with EINTR. waitExitWith would then poll once
		// more, so wait here until the exit is seen.
		for {
			n, err := unix.Poll(fds, -1)
			if !errors.Is(err, unix.EINTR) {
				return n, err
			}
		}
	}
	if !f.waitExitWith(poll, 10*time.Second) {
		t.Fatal("waitExitWith missed an exit that happened before the deadline")
	}
	if calls != 2 {
		t.Fatalf("polls = %d, want 2", calls)
	}
}
