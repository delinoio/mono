// SPDX-License-Identifier: Apache-2.0

//go:build windows

package atomicfile

import (
	crand "crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// stageShareMode lets a canceled writer's open staging handle stay removable.
// Go's os.CreateTemp omits FILE_SHARE_DELETE, so another goroutine or process
// cannot recover an abandoned stage while its sync call is still pending.
const stageShareMode = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

// createRandomStage creates a private temporary file with FILE_SHARE_DELETE
// so an abandoned stage is removable before its writer closes the handle.
func createRandomStage(dir, pattern string) (*os.File, error) {
	prefix, suffix, err := splitTempPattern(pattern)
	if err != nil {
		return nil, &os.PathError{Op: "createtemp", Path: pattern, Err: err}
	}
	prefix = filepath.Join(dir, prefix)
	for range 10000 {
		name := prefix + crand.Text() + suffix
		f, err := openStageFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.CREATE_NEW)
		if err == nil {
			return f, nil
		}
		if errors.Is(err, windows.ERROR_FILE_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, fs.ErrExist) {
			continue
		}
		return nil, &os.PathError{Op: "createtemp", Path: prefix + "*" + suffix, Err: err}
	}
	return nil, &os.PathError{Op: "createtemp", Path: prefix + "*" + suffix, Err: fs.ErrExist}
}

// openFixedStage opens the fixed staging path without truncating it and with
// FILE_SHARE_DELETE so recovery can remove an abandoned stage.
func openFixedStage(path string) (*os.File, error) {
	f, err := openStageFile(path, windows.GENERIC_WRITE, windows.OPEN_ALWAYS)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return f, nil
}

func openStageFile(name string, access, disposition uint32) (*os.File, error) {
	path, err := windows.UTF16PtrFromString(windowsStagePath(name))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(path, access, stageShareMode, nil, disposition, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), name), nil
}

// windowsStagePath applies the extended-length prefix to a long path, as
// os.OpenFile does for CreateFile calls. Relative paths are resolved against
// the working directory first, so a short relative name under a deep working
// directory still gets the prefix. Device namespaces and already prefixed paths
// are preserved unchanged.
func windowsStagePath(name string) string {
	return windowsStagePathWith(name, windowsFullPath)
}

func windowsFullPath(name string) (string, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, 260)
	for {
		n, err := windows.GetFullPathName(p, uint32(len(buf)), &buf[0], nil)
		if err != nil {
			return "", err
		}
		if int(n) < len(buf) {
			return windows.UTF16ToString(buf[:n]), nil
		}
		buf = make([]uint16, n+1)
	}
}

func splitTempPattern(pattern string) (prefix, suffix string, err error) {
	if i := strings.LastIndexByte(pattern, '*'); i >= 0 {
		prefix, suffix = pattern[:i], pattern[i+1:]
	} else {
		prefix, suffix = pattern, "*"
	}
	if strings.ContainsAny(prefix+suffix, string(filepath.Separator)) {
		return "", "", errors.New("pattern contains path separator")
	}
	return prefix, suffix, nil
}
