// SPDX-License-Identifier: Apache-2.0

//go:build !windows && !linux && !darwin

package agent

import (
	"errors"
	"os/exec"
	"syscall"
)

// otherUnixBackend keeps the earlier behaviour on a Unix system without a way
// to observe an exit without reaping: observe reaps the leader, and the group
// probe afterwards counts the leader's number only as long as a group member
// keeps it reserved.
type otherUnixBackend struct{ unixBackend }

func newBackend(cmd *exec.Cmd) groupBackend {
	return otherUnixBackend{newUnixBackend(cmd)}
}

func (b otherUnixBackend) observe() (Exit, observation, error) {
	return reapExit(b.cmd), observationReaped, nil
}

func (b otherUnixBackend) othersAlive() bool {
	err := syscall.Kill(-b.pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func (otherUnixBackend) release() {}
