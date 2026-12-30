// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package sandruntest

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// execGroup owns the process group until the exec finishes draining its output.
// guest.mu serializes startup and signals for an active group.
type execGroup struct {
	anchor           *exec.Cmd
	hold             *os.File
	process          *os.Process
	processStartTime int64
	signaled         bool
	// resolveAnchor finds the anchor program. It is nil outside tests, which
	// use it to simulate a host without a usable anchor.
	resolveAnchor func() (string, error)
	// signalGroup sends SIGKILL to the process group. It is nil outside tests,
	// which use it to deliver the signal to one member before the others.
	signalGroup func(pgid int) error
}

// useAnchorResolver replaces the anchor lookup. Tests call it before start.
func (group *execGroup) useAnchorResolver(resolve func() (string, error)) {
	group.resolveAnchor = resolve
}

// defaultExecAnchor is the preferred anchor program.
const defaultExecAnchor = "/bin/cat"

// resolveExecAnchor finds a program that blocks on stdin and keeps a process
// group alive. It prefers /bin/cat and falls back to a cat on the test host
// PATH, not on the request environment, so hosts that keep cat elsewhere (for
// example Nix-style layouts) or cannot execute /bin/cat still run the fixture.
func resolveExecAnchor() (string, error) { return findExecAnchor(defaultExecAnchor) }

// findExecAnchor returns preferred when it is a regular file that this process
// can execute, and otherwise the cat that the PATH of this process finds.
func findExecAnchor(preferred string) (string, error) {
	if info, err := os.Stat(preferred); err == nil && info.Mode().IsRegular() {
		// LookPath checks execute permission for a path that has a separator.
		if _, err := exec.LookPath(preferred); err == nil {
			return preferred, nil
		}
	}
	path, err := exec.LookPath("cat")
	if err != nil {
		return "", &execAnchorError{anchor: "cat", err: err}
	}
	return path, nil
}

func (group *execGroup) start(ctx context.Context, cmd *exec.Cmd) error {
	if cmd.Err != nil || ctx.Err() != nil {
		return cmd.Start()
	}
	read, write, err := os.Pipe()
	if err != nil {
		return err
	}
	defer read.Close()

	// Start the anchor first so even a fast-exiting command joins an
	// owned group. The anchor waits on its own pipe and uses no exec output
	// descriptors. Its PID stays reserved until release reaps it.
	resolve := group.resolveAnchor
	if resolve == nil {
		resolve = resolveExecAnchor
	}
	anchorPath, err := resolve()
	if err != nil {
		_ = write.Close()
		return asExecAnchorError(anchorPath, err)
	}
	anchor := exec.Command(anchorPath)
	anchor.Stdin = read
	anchor.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := anchor.Start(); err != nil {
		_ = write.Close()
		return asExecAnchorError(anchorPath, err)
	}
	group.anchor, group.hold = anchor, write
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: anchor.Process.Pid}
	if err := cmd.Start(); err != nil {
		return err
	}
	group.process = cmd.Process
	group.processStartTime = execChildStartTime(cmd.Process.Pid)
	return nil
}

func (group *execGroup) close() { _ = group.cancel(false) }

func (group *execGroup) cancel(deadline bool) error {
	if group.signaled {
		return os.ErrProcessDone
	}
	// A descendant can keep a pipe open after the direct child exits.
	// Skip the deadline signal even if Wait has yet to reap the child.
	process := group.process
	if deadline && (errors.Is(process.Signal(syscall.Signal(0)), os.ErrProcessDone) || execChildExited(process.Pid, group.processStartTime)) {
		return os.ErrProcessDone
	}
	// Kill the direct child first. A group signal reaches the members one at a
	// time, so a shell that waits for a descendant could see it die and exit
	// with status 0 before its own signal arrives. This also stops a direct
	// child that moved out of the group.
	directErr := process.Kill()
	signal := group.signalGroup
	if signal == nil {
		signal = func(pgid int) error { return syscall.Kill(-pgid, syscall.SIGKILL) }
	}
	err := signal(group.anchor.Process.Pid)
	group.signaled = err == nil || errors.Is(err, syscall.ESRCH)
	if errors.Is(err, syscall.ESRCH) {
		return directErr
	}
	return err
}

// release runs after the caller disarms both paths that can signal the group.
func (group *execGroup) release() {
	if group.anchor != nil {
		_ = group.hold.Close()
		// Reap promptly even if the anchor is stopped and cannot read EOF.
		_ = group.anchor.Process.Kill()
		_ = group.anchor.Wait()
	}
}
