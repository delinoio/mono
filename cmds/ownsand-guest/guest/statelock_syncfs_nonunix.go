// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !unix

package guest

// syncUnopenableDirectory skips the directory: syncRecordDirectory is a no-op
// on Windows, so no directory of the state path needs a flush there.
func syncUnopenableDirectory(string, string, string, error) error { return nil }
