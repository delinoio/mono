// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import "fmt"

// DiskSizeKind names the disk whose minimum size a DiskSizeError reports.
type DiskSizeKind int

const (
	// DiskSizeLinuxBase is the raw Linux base image disk.
	DiskSizeLinuxBase DiskSizeKind = iota + 1
	// DiskSizeWindows is the Windows guest disk (the image or snapshot VHDX).
	DiskSizeWindows
	// DiskSizeSnapshot is the disk of a snapshot that a new sandbox starts
	// from (local, imported or template restore).
	DiskSizeSnapshot
)

// DiskSizeError reports a requested disk that is smaller than the disk the
// sandbox starts from. It wraps ErrUnsupported, so the sandbox manager maps
// it to a failed precondition, and carries only the two sizes so that the
// manager can report them without host paths or runtime detail.
type DiskSizeError struct {
	Kind         DiskSizeKind
	RequestedGiB int64
	// RequiredGiB is the minimum size, rounded up to whole GiB.
	RequiredGiB int64
}

// Error describes the rejection for logs.
func (e *DiskSizeError) Error() string {
	if e.Kind == DiskSizeWindows {
		return fmt.Sprintf("%v: the Windows disk needs at least %d GiB, not the requested %d GiB",
			ErrUnsupported, e.RequiredGiB, e.RequestedGiB)
	}
	if e.Kind == DiskSizeSnapshot {
		return fmt.Sprintf("%v: the snapshot disk needs at least %d GiB, not the requested %d GiB",
			ErrUnsupported, e.RequiredGiB, e.RequestedGiB)
	}
	return fmt.Sprintf("%v: the Linux base image needs at least %d GiB of disk (requested %d GiB)",
		ErrUnsupported, e.RequiredGiB, e.RequestedGiB)
}

// Unwrap lets errors.Is match ErrUnsupported.
func (e *DiskSizeError) Unwrap() error { return ErrUnsupported }
