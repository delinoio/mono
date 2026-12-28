// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package atomicfile

// IsTransientReplaceError reports whether err is a rename failure that a retry
// can resolve. On Linux and macOS a rename replaces a destination that another
// process has open, so no error is transient and ReplaceContext renames
// once.
func IsTransientReplaceError(error) bool { return false }
