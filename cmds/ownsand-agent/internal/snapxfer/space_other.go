// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package snapxfer

import (
	"errors"
	"syscall"
)

// IsDiskExhausted reports whether err means that the volume is full or that a
// disk quota is used up.
func IsDiskExhausted(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}
