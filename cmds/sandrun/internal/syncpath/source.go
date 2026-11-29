// SPDX-License-Identifier: Apache-2.0

// Package syncpath anchors local transfer paths for SandRun commands.
package syncpath

import (
	"path/filepath"
	"runtime"
	"strings"
)

// FromWorkDir anchors a local transfer path to workDir. An empty path uses workDir.
func FromWorkDir(workDir, path string) string {
	if path == "" {
		return workDir
	}
	if filepath.IsAbs(path) {
		return path
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(workDir, path)
	}
	// Unix resolves each component in order. Joining with filepath.Join could
	// erase a missing component or a symbolic link before a following "..".
	if workDir == "" || strings.HasSuffix(workDir, "/") {
		return workDir + path
	}
	return workDir + "/" + path
}
