// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !darwin && !linux

package processrt

import (
	"context"
	"log/slog"
	"os/exec"
	"syscall"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/launcher"
	"github.com/delinoio/mono/internal/procgroup"
)

func (v *vm) excludeSupervisorProcess() {}

func startHelper(_ context.Context, cmd *exec.Cmd, _ *slog.Logger) (helperProcess, helperEnd, error) {
	procgroup.Set(cmd)
	if err := launcher.Start(cmd); err != nil {
		return helperProcess{}, neverStartedEnd(), err
	}
	helper := helperProcess{
		pid:    cmd.Process.Pid,
		signal: func(sig syscall.Signal) error { return procgroup.Signal(cmd.Process, sig) },
	}
	// The agent is the parent of the helper here, so its own wait reaps the
	// helper and proves the exit.
	done := make(chan helperExit, 1)
	go func() {
		_ = cmd.Wait()
		done <- helperExitVerified
	}()
	return helper, helperEnd{done: done, reconfirm: func(context.Context) helperExit {
		return helperExitUnconfirmed
	}}, nil
}
