// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package eventlog

// SyncParentDirectory retains file-content sync on Windows, where the bridge
// has no documented directory flush that works without volume privileges.
// Replace this fallback when a supported directory flush can be used.
func SyncParentDirectory(string) error { return nil }
