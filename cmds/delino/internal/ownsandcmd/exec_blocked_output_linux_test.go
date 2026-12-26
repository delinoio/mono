// SPDX-License-Identifier: Apache-2.0

//go:build linux

package ownsandcmd

import "golang.org/x/sys/unix"

// pipeQueuedRequest is the ioctl request that returns the number of unread
// bytes of a pipe (FIONREAD).
const pipeQueuedRequest = unix.TIOCINQ
