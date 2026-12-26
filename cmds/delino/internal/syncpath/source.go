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

// isWindowsSeparator reports whether c separates Windows path elements. Windows
// accepts both spellings, so the check must not depend on the host platform.
func isWindowsSeparator(c byte) bool {
	return c == '\\' || c == '/'
}

// windowsRootedOnVolume resolves a path that has a root but no volume, such as
// "\checkout" or "/checkout", against the volume of the working directory. On
// Windows such a path is not absolute because it names no drive; it means the
// root of the current drive, so joining it below the working directory would
// resolve it in the wrong place. It reports false when the path is not of that
// form: a path that starts with two separators is the UNC form (or ambiguous),
// and a path without a leading separator is relative. The helper uses no
// path/filepath behavior, so tests can run it on every platform; the caller
// cleans the result with the host's separator rules.
func windowsRootedOnVolume(workDirVolume, path string) (string, bool) {
	if path == "" || !isWindowsSeparator(path[0]) {
		return "", false
	}
	if len(path) > 1 && isWindowsSeparator(path[1]) {
		return "", false
	}
	return workDirVolume + path, true
}

// fromWorkDirWindows anchors a path that is not absolute. A drive-relative path
// such as "C:checkout" has a volume name but no root, so joining it unchanged
// would embed the drive letter in the middle of the result.
func fromWorkDirWindows(workDir, path string) string {
	vol := filepath.VolumeName(path)
	if vol == "" {
		if rooted, ok := windowsRootedOnVolume(filepath.VolumeName(workDir), path); ok {
			return filepath.Clean(rooted)
		}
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
