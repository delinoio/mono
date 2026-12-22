// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package e2e

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/procgroup"
)

// launcherGroup is the process group of one launcher run. An anchor child of
// the fixture leads the group and the launcher joins it. The fixture owns the
// group until it reaps the anchor: until then the kernel gives the anchor's
// PID, and so the group ID, to no other process, even after every member has
// exited. After the reap the number can name an unrelated group, so the
// fixture never selects it again.
type launcherGroup struct {
	// killGroup sends SIGKILL to the group and reapAnchor ends the ownership.
	killGroup  func() error
	reapAnchor func()

	mu sync.Mutex
	// killed records that a group kill succeeded, and released that the
	// anchor was reaped.
	killed, released bool
}

// kill sends SIGKILL to the group. Without ownership it selects no group and
// returns os.ErrProcessDone.
func (g *launcherGroup) kill() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.killLocked()
}

func (g *launcherGroup) killLocked() error {
	if g.released {
		return os.ErrProcessDone
	}
	err := g.killGroup()
	if err == nil {
		g.killed = true
	}
	return err
}

// release kills the group for the last time and then reaps the anchor. A
// later call does nothing.
func (g *launcherGroup) release() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.released {
		return nil
	}
	err := g.killLocked()
	// Workaround: macOS answers EPERM, not success, for a group that holds
	// only zombies. After an earlier kill the unreaped anchor is such a
	// zombie. The exception applies only on darwin after a successful kill.
	// Remove it when darwin reports success for a zombie-only group.
	zombiesOnly := runtime.GOOS == "darwin" && g.killed && errors.Is(err, syscall.EPERM)
	if zombiesOnly || errors.Is(err, syscall.ESRCH) {
		err = nil
	}
	g.released = true
	g.reapAnchor()
	return err
}

// ownLauncherGroup starts the anchor and prepares cmd, which must come from
// exec.CommandContext, to join its group. A canceled context kills the group.
// The caller must call release after cmd.Run returns.
func ownLauncherGroup(cmd *exec.Cmd) (*launcherGroup, error) {
	// cat blocks on its stdin pipe. The pipe also ends the anchor if the
	// test process dies before release.
	anchor := exec.Command("cat")
	procgroup.Set(anchor)
	if _, err := anchor.StdinPipe(); err != nil {
		return nil, fmt.Errorf("create the launcher group anchor pipe: %w", err)
	}
	if err := anchor.Start(); err != nil {
		return nil, fmt.Errorf("start the launcher group anchor: %w", err)
	}
	group := &launcherGroup{
		killGroup: func() error { return procgroup.Signal(anchor.Process, syscall.SIGKILL) },
		reapAnchor: func() {
			// Also stop an anchor that the group kill did not reach, so
			// that Wait cannot block.
			_ = anchor.Process.Kill()
			_ = anchor.Wait()
		},
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: anchor.Process.Pid}
	cmd.Cancel = func() error {
		err := group.kill()
		// The anchor keeps the kill successful after the launcher exited.
		// Preserve the normal exit result of a finished launcher.
		if err == nil && errors.Is(cmd.Process.Signal(syscall.Signal(0)), os.ErrProcessDone) {
			return os.ErrProcessDone
		}
		return err
	}
	return group, nil
}

// TestTypeScriptSDKLauncherGroupOwnership drives the ownership of a group
// with synthetic kill and reap events: the group is selected only before the
// anchor is reaped.
func TestTypeScriptSDKLauncherGroupOwnership(t *testing.T) {
	t.Parallel()
	zombieOnly := error(syscall.EPERM)
	if runtime.GOOS == "darwin" {
		zombieOnly = nil
	}
	for _, tc := range []struct {
		name string
		// killErrs are the results of the group kills, in call order.
		killErrs []error
		// cancel kills the group before the release, as cmd.Cancel does.
		cancel bool
		want   error
	}{
		{name: "launcher exit", killErrs: []error{nil}},
		{name: "cancel", killErrs: []error{nil, nil}, cancel: true},
		{name: "cancel leaves zombies only", killErrs: []error{nil, syscall.EPERM}, cancel: true, want: zombieOnly},
		{name: "group already gone", killErrs: []error{syscall.ESRCH}},
		{name: "kill not permitted", killErrs: []error{syscall.EPERM}, want: syscall.EPERM},
		{name: "kill failure", killErrs: []error{syscall.EINVAL}, want: syscall.EINVAL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var events, wantEvents []string
			killErrs := tc.killErrs
			group := &launcherGroup{
				killGroup: func() error {
					events = append(events, "kill")
					if len(killErrs) == 0 {
						t.Error("the group was selected more often than expected")
						return nil
					}
					err := killErrs[0]
					killErrs = killErrs[1:]
					return err
				},
				reapAnchor: func() { events = append(events, "reap") },
			}
			if tc.cancel {
				if err := group.kill(); err != nil {
					t.Fatalf("kill of an owned group = %v", err)
				}
				wantEvents = append(wantEvents, "kill")
			}
			if err := group.release(); !errors.Is(err, tc.want) {
				t.Errorf("release = %v, want %v", err, tc.want)
			}
			wantEvents = append(wantEvents, "kill", "reap")

			// The fixture owns no member now: nothing selects the group.
			if err := group.kill(); !errors.Is(err, os.ErrProcessDone) {
				t.Errorf("kill after release = %v, want %v", err, os.ErrProcessDone)
			}
			if err := group.release(); err != nil {
				t.Errorf("second release = %v", err)
			}
			if !slices.Equal(events, wantEvents) {
				t.Errorf("events = %q, want %q", events, wantEvents)
			}
		})
	}
}

// TestTypeScriptSDKLauncherGroupOutlivesLauncher checks with real processes
// that the group stays owned after the launcher is reaped, and that release
// ends it.
func TestTypeScriptSDKLauncherGroupOutlivesLauncher(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	bin, args := helperArgs()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), envHelperMode+"="+string(helperExit))
	group, err := ownLauncherGroup(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = group.release() }()
	if err := cmd.Run(); err != nil {
		t.Fatalf("launcher failed: %v", err)
	}
	pgid := cmd.SysProcAttr.Pgid
	if pgid == 0 || pgid == cmd.Process.Pid {
		t.Fatalf("launcher %d runs in group %d, want the group of another process", cmd.Process.Pid, pgid)
	}
	// The launcher is reaped and had no descendants; the anchor holds the ID.
	if err := syscall.Kill(-pgid, 0); err != nil {
		t.Fatalf("group %d after the launcher was reaped: %v", pgid, err)
	}
	// A late cancellation must not replace the normal exit result.
	if err := cmd.Cancel(); !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("cancel after the launcher was reaped = %v, want %v", err, os.ErrProcessDone)
	}
	if err := group.release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := syscall.Kill(-pgid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("group %d after release = %v, want %v", pgid, err, syscall.ESRCH)
	}
}
