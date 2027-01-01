// SPDX-License-Identifier: FSL-1.1-ALv2

package service

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Matches checks the active and retained copies without recovery. Setup
// can skip a repeated installation without stopping running sandboxes.
// A self-update may have replaced just the working copy since launch.
func (p Payloads) Matches(agent []byte) bool {
	raw, err := os.ReadFile(filepath.Join(p.Dir, payloadSelection))
	if err != nil {
		return false
	}
	var selected payloadSelectionRecord
	if json.Unmarshal(raw, &selected) != nil || selected.Current != digestBytes(agent) {
		return false
	}
	for _, path := range []string{p.working(selected.Current), p.retained(selected.Current), filepath.Join(p.Dir, "ownsand-service.exe")} {
		changed, err := (Payload{Path: path, Digest: selected.Current}).published()
		if err != nil || changed {
			return false
		}
	}
	return true
}

// InstallerLockName is the Windows package's setup lock in the launcher directory.
const InstallerLockName = "installer.lock"

// IsServiceFile limits setup cleanup to files owned by the launcher.
func IsServiceFile(name string) bool {
	return name == InstallerLockName || name == "setup.lock" || name == payloadSelection || name == "ownsand-service.exe" ||
		oldPayloadName.MatchString(name) || stagingPayloadName.MatchString(name) || stagingSelectionName.MatchString(name)
}

// PackageStateDirName is the setup file that records the state directory of
// the installed service.
const PackageStateDirName = "package-state-dir"

// IsSetupFile reports whether a regular file named name in the launcher
// directory is created by Windows setup and removed by uninstall. notices
// lists the notice file names that the setup package writes. A temporary file
// that store.WriteFileAtomic left after an interrupted write belongs to setup
// when it stages one of these files.
func IsSetupFile(name string, notices []string) bool {
	return name == PackageStateDirName || IsServiceFile(name) || slices.Contains(notices, name) ||
		isAtomicWriteTemp(name, "ownsand-service.exe") || isAtomicWriteTemp(name, PackageStateDirName) ||
		slices.ContainsFunc(notices, func(notice string) bool { return isAtomicWriteTemp(name, notice) })
}

// isAtomicWriteTemp reports whether name is the temporary file that
// store.WriteFileAtomic creates next to target: .<target>.tmp-<digits>.
func isAtomicWriteTemp(name, target string) bool {
	digits, ok := strings.CutPrefix(name, "."+target+".tmp-")
	if !ok || digits == "" {
		return false
	}
	for _, digit := range digits {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

// RemoveSetupFiles removes the regular files that Windows setup created from
// the launcher directory dir. It keeps the installer lock, every unrelated
// entry and the directory itself, so removing dir still fails while an
// unrelated entry exists.
func RemoveSetupFiles(dir string, notices []string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == InstallerLockName || !entry.Type().IsRegular() || !IsSetupFile(name, notices) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
