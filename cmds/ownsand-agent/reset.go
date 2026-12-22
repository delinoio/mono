// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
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

// resetState is the local state reset of the reset command; tests replace it
// to inject a failure that is hard to produce on demand, such as an
// enrollment lock wait that expires.
var resetState = resetLocalState

// stopForReset verifies and stops the Firecracker VMs of the reset; tests
// replace it to control the process source (boot ID) of the launch record
// check, so that a fixture does not depend on the procfs of the host that
// runs it.
var stopForReset = fcrt.StopForReset

// resetStopError marks a reset that kept the local data because it could not
// verify or stop a Firecracker VM. The VM may still use its tap device and
// the nftables rules, so the host network clean-up must not run.
type resetStopError struct{ err error }

func (e *resetStopError) Error() string {
	return fmt.Sprintf("reset Firecracker VMs: %v. Local data kept. Resolve the failure and run reset again", e.err)
}

func (e *resetStopError) Unwrap() error { return e.err }

// resetUnverifiedError marks a Firecracker reset that failed before it
// checked the launch records, for example at an enrollment lock that cannot
// be opened or taken. A recorded VM may still run, so the host network
// clean-up must not run.
type resetUnverifiedError struct{ err error }

func (e *resetUnverifiedError) Error() string { return e.err.Error() }

func (e *resetUnverifiedError) Unwrap() error { return e.err }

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

func resetLocalState(cfg config.Config) error {
	if cfg.Runtime != config.RuntimeKindFirecracker {
		return store.ResetDir(cfg.StateDir)
	}
	// Address the VM directory under the same resolved root that the wipe
	// locks and deletes. An absent root needs no resolution: reset returns
	// before it calls the callback.
	root, err := store.ResolveStateDir(cfg.StateDir)
	if errors.Is(err, os.ErrNotExist) {
		root, err = cfg.StateDir, nil
	}
	if err != nil {
		return &resetUnverifiedError{err: fmt.Errorf("resolve state directory: %w", err)}
	}
	checked := false
	err = store.ResetDirBeforeWipe(root, func() error {
		logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
		if err := stopForReset(filepath.Join(root, store.VMsDir), logger); err != nil {
			return &resetStopError{err: err}
		}
		checked = true
		return nil
	})
	var stopErr *resetStopError
	if err == nil || checked || errors.As(err, &stopErr) || isRegularFile(root) {
		return err
	}
	return &resetUnverifiedError{err: err}
}

// isRegularFile reports whether path is a regular file. Such a state path
// holds no launch records, so there is no VM to check.
func isRegularFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}
