// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package acp

import "os"

func isWindowsReparsePoint(os.FileInfo) bool { return false }
