// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"errors"
	"fmt"
	"syscall"

	"golang.org/x/sys/windows"
)

// fullBufferError returns the error of a frame write that sent n bytes. A
// Windows socket reports a full send buffer as WSAENOBUFS, which does not
// match syscall.ENOBUFS, the only error for which the switch of
// gvisor-tap-vsock sends a frame again, so the returned error matches both.
// An error with a part of the frame sent stays unchanged: the whole frame must
// not follow that part on the stream.
//
// This works around the switch of gvisor-tap-vsock, and only for the frame
// writes of linkWriter. Remove it when that switch also sends a frame again
// after WSAENOBUFS.
func fullBufferError(n int, err error) error {
	if n == 0 && errors.Is(err, windows.WSAENOBUFS) {
		return fmt.Errorf("%w: %w", syscall.ENOBUFS, err)
	}
	return err
}
