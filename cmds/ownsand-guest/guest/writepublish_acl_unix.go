// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix && !darwin

package guest

// POSIX ACLs use the group mode bits as an access mask.
func verifyWriteReservationACL(int) error { return nil }
