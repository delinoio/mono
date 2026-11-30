// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !linux

package fcrt

import (
	"fmt"
	"log/slog"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// NewRuntime fails: Firecracker needs a Linux host with KVM.
func NewRuntime(Options) (vmruntime.Runtime, error) {
	return nil, fmt.Errorf("%w: the Firecracker runtime needs a Linux host with KVM", vmruntime.ErrUnsupported)
}

// StopForReset is a no-op on hosts where Firecracker cannot run.
func StopForReset(string, *slog.Logger) error { return nil }
