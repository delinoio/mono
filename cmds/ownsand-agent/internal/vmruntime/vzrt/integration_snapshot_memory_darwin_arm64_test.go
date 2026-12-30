// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && arm64

package vzrt_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/Code-Hex/vz/v3"
)

func snapshotMemoryUnavailable(t *testing.T) string {
	t.Helper()
	// In VZ v3.8.0, the keyboard constructor checks the same host and SDK
	// availability as save and restore without requiring a VM or a state file.
	// Replace this probe when VZ exposes the save and restore availability check.
	if _, err := vz.NewMacKeyboardConfiguration(); err != nil {
		if errors.Is(err, vz.ErrUnsupportedOSVersion) || errors.Is(err, vz.ErrBuildTargetOSVersion) {
			return fmt.Sprintf("macOS 14 save and restore APIs are unavailable: %v", err)
		}
		t.Fatalf("check macOS 14 save and restore API availability: %v", err)
	}
	return ""
}
