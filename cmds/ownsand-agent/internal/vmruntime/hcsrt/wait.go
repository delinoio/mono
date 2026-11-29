// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"errors"
	"fmt"
)

func waitGuestResult(ready <-chan error, exited <-chan struct{}) error {
	select {
	case err := <-ready:
		if err != nil {
			return fmt.Errorf("hcsrt: guest helper not ready: %w", err)
		}
		select {
		case <-exited:
			return errors.New("hcsrt: the VM stopped during boot")
		default:
			return nil
		}
	case <-exited:
		return errors.New("hcsrt: the VM stopped during boot")
	}
}
