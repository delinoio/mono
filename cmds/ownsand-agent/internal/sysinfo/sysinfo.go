// SPDX-License-Identifier: FSL-1.1-ALv2

// Package sysinfo reads the host facts of the capability report: host OS,
// architecture, logical CPUs, memory and free disk.
package sysinfo

import (
	"math"
	"runtime"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// HostOS returns the HostOs of the running agent.
func HostOS() ownsandv1.HostOs {
	switch runtime.GOOS {
	case "linux":
		return ownsandv1.HostOs_HOST_OS_LINUX
	case "darwin":
		return ownsandv1.HostOs_HOST_OS_MACOS
	case "windows":
		return ownsandv1.HostOs_HOST_OS_WINDOWS
	}
	return ownsandv1.HostOs_HOST_OS_UNSPECIFIED
}

// Arch returns the Arch of the running agent.
func Arch() ownsandv1.Arch {
	switch runtime.GOARCH {
	case "amd64":
		return ownsandv1.Arch_ARCH_AMD64
	case "arm64":
		return ownsandv1.Arch_ARCH_ARM64
	}
	return ownsandv1.Arch_ARCH_UNSPECIFIED
}

// Platform returns the release platform name, for example "linux-amd64".
func Platform() string {
	return runtime.GOOS + "-" + runtime.GOARCH
}

// LogicalCPUs returns the number of logical CPUs of the host. On Windows it
// counts every processor group, because runtime.NumCPU only sees the group
// of the agent process.
func LogicalCPUs() int32 {
	return hostLogicalCPUs()
}

// clampCPUCount converts a CPU count to int32, using fallback when the count
// is zero (the probe failed) and saturating at math.MaxInt32.
func clampCPUCount(count uint32, fallback int) int32 {
	if count == 0 {
		count = uint32(max(fallback, 1))
	}
	return int32(min(count, math.MaxInt32))
}

// MemoryMiB returns the physical memory in MiB, or 0 when unknown.
func MemoryMiB() int64 {
	b, err := memoryBytes()
	if err != nil {
		return 0
	}
	return int64(b >> 20)
}

// FreeDiskBytes returns the free bytes of the file system of dir that the
// agent can use. Counts above math.MaxInt64 are clamped to math.MaxInt64.
func FreeDiskBytes(dir string) (int64, error) {
	return freeDiskBytes(dir)
}
