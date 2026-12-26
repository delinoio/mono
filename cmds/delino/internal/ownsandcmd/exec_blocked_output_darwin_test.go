// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package ownsandcmd

// pipeQueuedRequest is the ioctl request that returns the number of unread
// bytes of a pipe: FIONREAD, _IOR('f', 127, int). golang.org/x/sys/unix does
// not define it for darwin.
const pipeQueuedRequest = 0x4004667f
