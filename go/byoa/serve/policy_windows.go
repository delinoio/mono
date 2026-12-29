// SPDX-License-Identifier: Apache-2.0

package serve

import (
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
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

	buffer := make([]uint16, windows.MAX_PATH)
	for {
		const normalizedDOSPath = 0 // FILE_NAME_NORMALIZED | VOLUME_NAME_DOS
		size, err := windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), normalizedDOSPath)
		if err != nil {
			return resolvedDirectory{}, fmt.Errorf("the directory could not be resolved")
		}
		if size < uint32(len(buffer)) {
			return windowsDirectoryPaths(windows.UTF16ToString(buffer[:size]), path)
		}
		buffer = make([]uint16, size)
	}
}

func windowsDirectoryPaths(finalPath, resolvedPath string) (resolvedDirectory, error) {
	if share, ok := strings.CutPrefix(finalPath, `\\?\UNC\`); ok {
		// Keep the mapped drive path for agents that require a drive letter.
		return resolvedDirectory{canonical: `\\` + share, driverPath: resolvedPath}, nil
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
