// SPDX-License-Identifier: FSL-1.1-ALv2

package service

import (
	"encoding/json"
	"os"
	"path/filepath"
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
