// SPDX-License-Identifier: Apache-2.0

package serve

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

const (
	normalizedDOSPath  uint32 = 0 // FILE_NAME_NORMALIZED | VOLUME_NAME_DOS
	normalizedGUIDPath uint32 = 1 // FILE_NAME_NORMALIZED | VOLUME_NAME_GUID
)

func resolveDirectoryTarget(path string) (resolvedDirectory, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return resolvedDirectory{}, fmt.Errorf("the directory could not be resolved")
	}
	// Open the target so Windows follows junctions left by EvalSymlinks.
	handle, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return resolvedDirectory{}, fmt.Errorf("the directory could not be resolved")
	}
	defer windows.CloseHandle(handle)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil || info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return resolvedDirectory{}, fmt.Errorf("the path is not a directory")
	}

	return resolveWindowsDirectoryPaths(path, func(volume uint32) (string, error) {
		return finalWindowsPath(handle, volume)
	})
}

func resolveWindowsDirectoryPaths(path string, finalPath func(uint32) (string, error)) (resolvedDirectory, error) {
	final, err := finalPath(normalizedDOSPath)
	if errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		// Windows can name a local volume by GUID even if it has no DOS path.
		final, err = finalPath(normalizedGUIDPath)
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		// SMB may require access to ancestor directories to report the normalized path.
		return resolvedDirectory{}, fmt.Errorf("Windows denied access while resolving the final directory path")
	}
	if err != nil {
		return resolvedDirectory{}, fmt.Errorf("the directory could not be resolved")
	}
	return windowsDirectoryPaths(final, path)
}

func finalWindowsPath(handle windows.Handle, volume uint32) (string, error) {
	buffer := make([]uint16, windows.MAX_PATH)
	for {
		size, err := windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), volume)
		if err != nil {
			return "", err
		}
		if size < uint32(len(buffer)) {
			return windows.UTF16ToString(buffer[:size]), nil
		}
		buffer = make([]uint16, size)
	}
}

func windowsDirectoryPaths(finalPath, resolvedPath string) (resolvedDirectory, error) {
	if share, ok := strings.CutPrefix(finalPath, `\\?\UNC\`); ok {
		// Keep the mapped drive path for agents that require a drive letter.
		return resolvedDirectory{canonical: `\\` + share, driverPath: resolvedPath}, nil
	}
	if volume := filepath.VolumeName(finalPath); strings.HasPrefix(volume, `\\?\Volume{`) &&
		strings.HasSuffix(volume, "}") && strings.HasPrefix(finalPath[len(volume):], `\`) {
		// The namespace prefix is part of the volume name in GUID paths.
		return resolvedDirectory{canonical: finalPath, driverPath: resolvedPath}, nil
	}
	path, ok := strings.CutPrefix(finalPath, `\\?\`)
	if !ok || len(filepath.VolumeName(path)) != 2 || !filepath.IsAbs(path) {
		return resolvedDirectory{}, fmt.Errorf("the directory could not be resolved")
	}
	driverPath := path
	// These names require the Win32 namespace prefix to keep their meaning.
	relative := path[3:]
	if relative != "" && !filepath.IsLocal(relative) {
		driverPath = finalPath
	}
	for _, component := range strings.Split(relative, `\`) {
		if strings.HasSuffix(component, ".") || strings.HasSuffix(component, " ") {
			driverPath = finalPath
			break
		}
	}
	return resolvedDirectory{canonical: path, driverPath: driverPath}, nil
}
