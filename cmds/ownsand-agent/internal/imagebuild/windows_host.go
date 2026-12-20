// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"debug/pe"
	"fmt"
)

// windowsNativeMachine reports the native machine type (an IMAGE_FILE_MACHINE
// value) of the Windows host, not the architecture of this process: an amd64
// agent that runs under emulation on a Windows Arm64 host reports Arm64. The
// Windows build replaces it with the IsWow64Process2 probe, and a test replaces
// it through SetWindowsNativeMachineForTest.
var windowsNativeMachine = probeWindowsNativeMachine

// SetWindowsNativeMachineForTest replaces the probe of the native Windows
// machine type and returns a function that restores the previous probe. The
// probe returns an IMAGE_FILE_MACHINE value or an error. It is not safe for
// concurrent use, so a test that calls it must not run in parallel with a
// build preflight.
func SetWindowsNativeMachineForTest(probe func() (uint16, error)) (restore func()) {
	previous := windowsNativeMachine
	windowsNativeMachine = probe
	return func() { windowsNativeMachine = previous }
}

// checkWindowsHostMachine admits only a native x64 Windows host: the Windows
// image builder boots an x64 guest through Hyper-V, and an HCS DLL and an
// elevated token do not establish that the host can run one. machine is the
// native machine type from the probe and probeErr its failure. A failed probe
// is an ordinary error, not ErrUnsupported, because the host is unknown.
func checkWindowsHostMachine(machine uint16, probeErr error) error {
	if probeErr != nil {
		return fmt.Errorf("imagebuild: detect the native architecture of the Windows host: %w", probeErr)
	}
	switch machine {
	case pe.IMAGE_FILE_MACHINE_AMD64:
		return nil
	case pe.IMAGE_FILE_MACHINE_ARM64:
		return fmt.Errorf("%w: this Windows host is Arm64, but the Windows image builder needs an x64 guest; build the image on a native x64 Windows Hyper-V host", ErrUnsupported)
	}
	return fmt.Errorf("%w: this Windows host has native machine type %#04x, but the Windows image builder needs an x64 guest; build the image on a native x64 Windows Hyper-V host", ErrUnsupported, machine)
}
