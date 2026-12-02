// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"errors"
	"fmt"
)

// errMacOSGuestStoppedDuringFirstBoot reports that the first-boot VM exited
// before provisioning could start.
var errMacOSGuestStoppedDuringFirstBoot = errors.New("imagebuild: the guest stopped during its first boot")

// awaitMacOSGuestReady waits for the readiness result or the VM exit. A
// select picks at random when both are ready, so after a successful readiness
// reply it checks the exit signal again: a reply that reached the builder
// before the VM exit must not start provisioning on a stopped VM.
func awaitMacOSGuestReady(ready <-chan error, exited <-chan struct{}) error {
	select {
	case err := <-ready:
		if err != nil {
			return fmt.Errorf("imagebuild: the guest helper did not answer after the first boot: %w", err)
		}
		select {
		case <-exited:
			return errMacOSGuestStoppedDuringFirstBoot
		default:
			return nil
		}
	case <-exited:
		return errMacOSGuestStoppedDuringFirstBoot
	}
}
