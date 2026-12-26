// SPDX-License-Identifier: Apache-2.0

package main

import "golang.org/x/sys/unix"

// fionread is the ioctl request that returns the unread bytes of a pipe. It is
// FIONREAD, which golang.org/x/sys/unix names TIOCINQ on Linux.
const fionread = unix.TIOCINQ
