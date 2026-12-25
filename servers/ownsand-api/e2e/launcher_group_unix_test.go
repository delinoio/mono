// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package e2e

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"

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
