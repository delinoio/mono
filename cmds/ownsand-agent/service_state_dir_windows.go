// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package main

import "path/filepath"

// serviceStateDirPath makes an explicit --state-dir absolute for a service
// definition. Windows keeps the lexical cleaning of filepath.Abs because the
// store does not resolve symlinks in the state directory path there.
func serviceStateDirPath(dir string) (string, error) {
	return filepath.Abs(dir)
}
