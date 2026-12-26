// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"syscall"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// The process runtime needs process-group signals (pause, resume, kill),
// which Windows does not provide; New fails on Windows.
const supported = false

var (
	sigStop = syscall.Signal(0)
	sigCont = syscall.Signal(0)
	sigKill = syscall.SIGKILL
)

var hostGuestOS, hostBaseImage = ownsandv1.GuestOs_GUEST_OS_WINDOWS, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS

// descendantGroups and signalGroupID exist only so that this package
// compiles on Windows, where New fails before any lifecycle call.
func descendantGroups(context.Context, int, func(context.Context) ([]process, error)) ([]int, error) {
	return nil, errors.ErrUnsupported
}

func signalGroupID(int, syscall.Signal) error { return errors.ErrUnsupported }

func signalSandboxGroups([]process, int, []int, syscall.Signal) error { return errors.ErrUnsupported }

// listProcesses exists only so that this package compiles on Windows.
func listProcesses(context.Context) ([]process, error) { return nil, errors.ErrUnsupported }

// processStopped exists only so that this package compiles on Windows.
func processStopped(context.Context, int) (bool, error) { return false, errors.ErrUnsupported }

func (*vm) pendingWorker(context.Context, map[int]bool) (process, error) {
	return process{}, errors.ErrUnsupported
}
