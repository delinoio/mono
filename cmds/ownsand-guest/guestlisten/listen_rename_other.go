// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !linux && !darwin && !windows

package guestlisten

import "errors"

// renameNoReplace is not implemented on this platform, so an entry that the
// stale socket cleanup moved aside stays where it is. Implement it with the
// first guest image for this platform.
func renameNoReplace(string, string) error { return errors.ErrUnsupported }
