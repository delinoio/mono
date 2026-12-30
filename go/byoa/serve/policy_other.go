// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package serve

import (
	"fmt"
	"os"
)

func resolveDirectoryTarget(path string) (resolvedDirectory, error) {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return resolvedDirectory{}, fmt.Errorf("the path is not a directory")
	}
	return resolvedDirectory{canonical: path, driverPath: path}, nil
}
