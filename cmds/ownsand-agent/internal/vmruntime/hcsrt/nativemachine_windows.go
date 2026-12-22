// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// NativeMachine returns the native machine type (an IMAGE_FILE_MACHINE value)
// of the Windows host, not the architecture of this process: an amd64 agent
// under Windows-on-Arm emulation still sees Arm64. It uses IsWow64Process2 for
// the current process, which needs Windows 10 version 1709 or later; a missing
// export is a probe failure, not a panic.
func NativeMachine() (uint16, error) {
	if err := windows.NewLazySystemDLL("kernel32.dll").NewProc("IsWow64Process2").Find(); err != nil {
		return 0, err
	}
	var process, native uint16
	if err := windows.IsWow64Process2(windows.CurrentProcess(), &process, &native); err != nil {
		return 0, fmt.Errorf("IsWow64Process2: %w", err)
	}
	return native, nil
}
