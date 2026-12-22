// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// StopForReset stops verified Firecracker processes before an offline reset.
// It uses the launch records without starting the runtime or removing files.
func StopForReset(vmsDir string, logger *slog.Logger) error {
	return stopForReset(vmsDir, newLinuxProcs(), exitTimeout, logger)
}

// StopForResetWithProcRoot is StopForReset that reads the process table and
// the boot ID below procRoot instead of /proc.
//
// Workaround note: the CLI reset tests cannot reach the unexported process
// source, and the live /proc of a restricted or containerized host can lack a
// readable boot ID, which fails a record check before the test's assertions.
// The function exists only so that those tests can point the check at a
// fixture tree. Production code calls StopForReset. Remove it when the CLI
// accepts an injected process source.
func StopForResetWithProcRoot(vmsDir, procRoot string, logger *slog.Logger) error {
	return stopForReset(vmsDir, linuxProcs{root: procRoot}, exitTimeout, logger)
}

func stopForReset(vmsDir string, host procHost, timeout time.Duration, logger *slog.Logger) error {
	info, err := os.Lstat(vmsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("fcrt: inspect VM directory: %w", err)
	}
	// Reset can remove a damaged layout. A file or a link in place of
	// the VM directory contains no launch records for this state directory.
	if !info.IsDir() {
		return nil
	}
	entries, err := os.ReadDir(vmsDir)
	if err != nil {
		return fmt.Errorf("fcrt: list VM directories: %w", err)
	}
	var errs []error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		if err := stopResetVM(host, filepath.Join(vmsDir, id), id, timeout, logger); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func stopResetVM(host procHost, dir, id string, timeout time.Duration, logger *slog.Logger) error {
	// A directory without a record can be cleaned even if its permissions
	// are wrong. An existing record that cannot be verified needs attention.
	if _, err := os.Lstat(filepath.Join(dir, launchRecordFile)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("fcrt: inspect launch record for sandbox %s: %w", id, err)
	}
	p, reason, err := verifyLaunch(host, dir, id)
	if err != nil {
		return fmt.Errorf("fcrt: verify launch record for sandbox %s (%s): %w", id, reason, err)
	}
	if p == nil {
		return nil
	}
	return stopOwnedProcess(p, timeout, logger)
}
