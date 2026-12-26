// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !cgo

package sysinfo

import "errors"

// Only the cgo production build can call Mach host statistics.
func readCPU() cpuTimes               { return cpuTimes{} }
func availableBytes() (uint64, error) { return 0, errors.New("Mach statistics require cgo") }
