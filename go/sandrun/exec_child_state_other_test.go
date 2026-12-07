// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package sandrun

// childTerminated keeps the signal-0 probe as the only exit signal where no
// /proc state file exists. A process that still answers the probe is live.
func childTerminated(int) (bool, error) { return false, nil }
