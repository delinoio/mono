// SPDX-License-Identifier: FSL-1.1-ALv2

package packaging

import "errors"

// RestartAfterSetupError restores a service stopped by setup when setup fails.
func RestartAfterSetupError(errp *error, wasRunning *bool, start func() error) {
	if *errp != nil && *wasRunning {
		*errp = errors.Join(*errp, start())
	}
}
