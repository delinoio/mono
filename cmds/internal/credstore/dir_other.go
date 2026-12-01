// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin

package credstore

import "os"

func makeStoreDir(dir string) error {
	return os.MkdirAll(dir, storeDirMode)
}
