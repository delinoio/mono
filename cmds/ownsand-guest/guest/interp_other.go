// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !linux

package guest

// isMissingInterpreter is always false outside Linux: Windows and macOS keep
// the not-exist mapping of start errors to PROGRAM_NOT_FOUND.
func isMissingInterpreter(error, string) bool { return false }
