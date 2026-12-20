// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package sandboxes

import "testing"

// The state directory uses the process owner's permissions on these platforms.
func requireTrustedProcess(*testing.T) {}
