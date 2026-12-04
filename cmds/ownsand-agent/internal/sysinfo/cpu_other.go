// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package sysinfo

import "runtime"

func hostLogicalCPUs() int32 {
	return clampCPUCount(uint32(runtime.NumCPU()), 1)
}
