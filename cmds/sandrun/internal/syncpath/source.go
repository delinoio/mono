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
		return fromWorkDirWindows(workDir, path)
	}
	// Unix resolves each component in order. Joining with filepath.Join could
	// erase a missing component or a symbolic link before a following "..".
	if workDir == "" || strings.HasSuffix(workDir, "/") {
		return workDir + path
	}
	return workDir + "/" + path
}

// fromWorkDirWindows anchors a path that is not absolute. A drive-relative path
// such as "C:checkout" has a volume name but no root, so joining it unchanged
// would embed the drive letter in the middle of the result.
func fromWorkDirWindows(workDir, path string) string {
	vol := filepath.VolumeName(path)
	if vol == "" {
		return filepath.Join(workDir, path)
	}
	if strings.EqualFold(vol, filepath.VolumeName(workDir)) {
		// The working directory is the current directory of that drive.
		return filepath.Join(workDir, path[len(vol):])
	}
	// Another drive: Windows resolves the path against that drive's current
	// directory, which only the operating system knows.
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}
