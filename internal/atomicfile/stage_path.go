// SPDX-License-Identifier: Apache-2.0

package atomicfile

import (
	"strings"
)

// windowsStagePathWith decides the extended-length form of name. fullPath
// resolves a relative name against the working directory; it is injected so
// the path rules are testable without a Windows host.
func windowsStagePathWith(name string, fullPath func(string) (string, error)) string {
	if hasWindowsExtendedPrefix(name) || isWindowsDevicePath(name) {
		return name
	}
	check := name
	if !isWindowsAbsPath(check) {
		resolved, err := fullPath(name)
		if err != nil {
			return name
		}
		if len(resolved) < 248 {
			return name
		}
		check = resolved
		name = resolved
	}
	if len(check) < 248 {
		return name
	}
	normalized := strings.ReplaceAll(name, "/", `\`)
	if strings.HasPrefix(normalized, `\\`) {
		return `\\?\UNC\` + strings.TrimPrefix(normalized, `\\`)
	}
	if isWindowsAbsPath(normalized) || strings.HasPrefix(normalized, `\`) {
		return `\\?\` + normalized
	}
	return name
}

func isWindowsAbsPath(name string) bool {
	if strings.HasPrefix(name, `\`) || strings.HasPrefix(name, `/`) {
		return true
	}
	return len(name) >= 3 && name[1] == ':' && isWindowsSeparator(name[2])
}

func hasWindowsExtendedPrefix(name string) bool {
	if len(name) >= 4 && isWindowsSeparator(name[0]) && isWindowsSeparator(name[1]) &&
		name[2] == '?' && isWindowsSeparator(name[3]) {
		return true
	}
	return len(name) >= 4 && name[:4] == `\??\`
}

func isWindowsDevicePath(name string) bool {
	return len(name) >= 4 && isWindowsSeparator(name[0]) && isWindowsSeparator(name[1]) &&
		name[2] == '.' && isWindowsSeparator(name[3])
}

func isWindowsSeparator(c byte) bool { return c == '\\' || c == '/' }
