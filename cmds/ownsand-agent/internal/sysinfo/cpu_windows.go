// SPDX-License-Identifier: FSL-1.1-ALv2

package sysinfo

import (
	"runtime"

	"golang.org/x/sys/windows"
)

// activeProcessorCount is a seam for tests. GetActiveProcessorCount with
// ALL_PROCESSOR_GROUPS sums the active logical processors of every processor
// group, so a host with more than 64 logical processors reports all of them.
// It returns 0 on failure.
var activeProcessorCount = func() uint32 {
	return windows.GetActiveProcessorCount(windows.ALL_PROCESSOR_GROUPS)
}

func hostLogicalCPUs() int32 {
	return clampCPUCount(activeProcessorCount(), runtime.NumCPU())
}
