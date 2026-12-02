// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

const gib = 1 << 30

// checkWindowsDiskSize rejects a requested Windows disk size that is below
// the virtual size of the copied source disk. A VHDX cannot shrink below
// its partitions, so a smaller request would boot a guest with more virtual
// capacity than the sandbox record and the control plane reservation
// account for. The request is compared after rounding up to vhdAlign, like
// the resize. The error is a *vmruntime.DiskSizeError, which wraps
// vmruntime.ErrUnsupported and which the sandbox
// manager reports as a failed precondition, and names both sizes in GiB
// (the required size rounded up).
func checkWindowsDiskSize(requested, actual int64) error {
	if (requested+vhdAlign-1)/vhdAlign*vhdAlign >= actual {
		return nil
	}
	return &vmruntime.DiskSizeError{
		Kind:         vmruntime.DiskSizeWindows,
		RequestedGiB: requested / gib,
		RequiredGiB:  (actual + gib - 1) / gib,
	}
}
