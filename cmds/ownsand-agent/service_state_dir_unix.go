// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package main

import (
	"os"
)

// serviceStateDirPath anchors an explicit --state-dir to the working
// directory for a service definition. It does not clean the path: the store
// resolves symlinks before it walks "..", so lexically collapsing
// "link/../state" would name another directory than the direct commands use.
// The service resolves the anchored path with the same store rules.
func serviceStateDirPath(dir string) (string, error) {
	if len(dir) > 0 && dir[0] == '/' {
		return dir, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return cwd + "/" + dir, nil
}
