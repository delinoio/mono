// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package store

import (
	"context"
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// Retry schedule of replaceFile. The total wait stays near one second.
const (
	replaceRetryDelay    = 10 * time.Millisecond
	replaceRetryAttempts = 100
)

// replaceFile moves the finished temporary file over the destination.
//
// On Windows the replacement fails with a sharing violation or access denied
// while another process has the destination open, for example a concurrent
// `ownsand-agent status` (os.ReadFile), a backup tool or antivirus. The
// replacement fails even if that handle shares delete access, so a reader
// cannot avoid it. Such a handle is short-lived, so the replacement retries
// for a bounded time before it reports the error; the caller keeps its
// previous report meanwhile. Other errors return at once. A context that ends
// before an attempt or during the wait returns the context error, and no
// further rename happens.
//
// Workaround scope: Windows only. Remove it if Windows replaces a destination
// that other processes have open.
func replaceFile(ctx context.Context, oldPath, newPath string) error {
	return replaceWithRetry(ctx, oldPath, newPath, os.Rename, isSharingError, replaceRetryDelay, replaceRetryAttempts)
}

func isSharingError(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
