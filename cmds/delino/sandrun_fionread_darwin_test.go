// SPDX-License-Identifier: Apache-2.0

package main

// fionread is the ioctl request that returns the unread bytes of a pipe,
// _IOR('f', 127, int). golang.org/x/sys/unix does not export it on macOS.
const fionread = 0x4004667f
