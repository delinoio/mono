// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/fcrt"
)

// cleanupHost is the host network clean-up of reset; tests replace it so
// that they never touch the network of the machine that runs them.
var cleanupHost = netpolicy.CleanupHost

// resetHost removes host resources that the Firecracker runtime creates
// outside the state directory: the sandbox tap devices and the nftables
// table (Linux only; a no-op elsewhere). It returns the joined failures of
// the resources that it could not delete; a resource that is already absent
// is not a failure.
func resetHost(cfg config.Config) error {
	if cfg.Runtime != config.RuntimeKindFirecracker {
		return nil
	}
	return cleanupHost(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
}

func resetState(cfg config.Config) error {
	if cfg.Runtime != config.RuntimeKindFirecracker {
		return store.ResetDir(cfg.StateDir)
	}
	return store.ResetDirBeforeWipe(cfg.StateDir, func() error {
		logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
		if err := fcrt.StopForReset(filepath.Join(cfg.StateDir, store.VMsDir), logger); err != nil {
			return fmt.Errorf("reset Firecracker VMs: %w. Local data kept. Resolve the failure and run reset again", err)
		}
		return nil
	})
}
