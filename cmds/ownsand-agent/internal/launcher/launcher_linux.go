// SPDX-License-Identifier: FSL-1.1-ALv2

package launcher

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

type request struct {
	ctx  context.Context
	cmd  *exec.Cmd
	done chan error
}

var (
	once     sync.Once
	requests chan request
)

// thread runs on its own locked OS thread and never unlocks it, so the
// thread lives as long as the agent process.
func thread(requests <-chan request) {
	runtime.LockOSThread()
	// Only this thread starts VM processes. Children inherit no_new_privs
	// across fork and exec, including the exec after dropping credentials.
	setupErr := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)
	for req := range requests {
		err := req.ctx.Err()
		if err == nil && setupErr != nil {
			err = fmt.Errorf("launcher: set no_new_privs: %w", setupErr)
		}
		if err == nil {
			err = req.cmd.Start()
		}
		req.done <- err
	}
}

func start(cmd *exec.Cmd) error {
	return StartContext(context.Background(), cmd)
}

// StartContext starts cmd bound to the agent process if ctx is still live
// when the launcher checks it. Once submitted, wait for the launch result so
// the caller can supervise any child that started.
func StartContext(ctx context.Context, cmd *exec.Cmd) error {
	once.Do(func() {
		requests = make(chan request)
		go thread(requests)
	})
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
	done := make(chan error)
	select {
	case requests <- request{ctx: ctx, cmd: cmd, done: done}:
	case <-ctx.Done():
		return ctx.Err()
	}
	return <-done
}
