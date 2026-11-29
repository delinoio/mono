// SPDX-License-Identifier: Apache-2.0

package atomicfile

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

const retryInterval = 10 * time.Millisecond

// Replace renames src over dst. It retries transient errors until the retry
// deadline and returns the last error when the budget expires. A zero budget
// allows one attempt.
//
// Antivirus scanners, the search indexer, and concurrent readers can hold the
// destination open without FILE_SHARE_DELETE. This can cause an access denied
// or sharing violation error even when the caller holds its own lock.
// cmd/go/internal/robustio retries these errors for the same reason. This
// workaround applies only to Windows renames in Replace. Remove it if callers
// no longer replace by renaming or use FILE_RENAME_FLAG_POSIX_SEMANTICS.
func Replace(src, dst string, retryTimeout time.Duration) error {
	deadline := time.Now().Add(retryTimeout)
	err := os.Rename(src, dst)
	for IsTransientReplaceError(err) {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		time.Sleep(min(remaining, retryInterval))
		if !time.Now().Before(deadline) {
			break
		}
		err = os.Rename(src, dst)
	}
	return err
}

// IsTransientReplaceError reports whether a Windows file operation failed
// with access denied or a sharing violation.
func IsTransientReplaceError(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
