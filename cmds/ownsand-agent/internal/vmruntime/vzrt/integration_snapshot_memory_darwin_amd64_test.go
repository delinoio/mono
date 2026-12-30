// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && amd64

package vzrt_test

import "testing"

func snapshotMemoryUnavailable(*testing.T) string {
	return "Virtualization.framework needs an Apple silicon build to save and restore memory"
}
