// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package netstack

// fullBufferError returns err unchanged: outside Windows a full send buffer is
// already syscall.ENOBUFS. See linkwrite_windows.go.
func fullBufferError(_ int, err error) error { return err }
