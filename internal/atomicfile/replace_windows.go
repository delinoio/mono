// SPDX-License-Identifier: Apache-2.0

//go:build windows

package atomicfile

import (
	"errors"

	"golang.org/x/sys/windows"
)

// IsTransientReplaceError reports whether err is an access denied or sharing
// violation error, the failures of a rename that another program can cause by
// holding the destination open for a short time. ReplaceContext retries them.
//
// Workaround: on Windows, MoveFileEx fails with ERROR_ACCESS_DENIED or
// ERROR_SHARING_VIOLATION while another program (an antivirus scanner, the
// search indexer, a backup tool or a concurrent reader) holds the destination
// open without FILE_SHARE_DELETE. Such a handle is short-lived, so
// ReplaceContext retries instead of failing. The Go toolchain retries the same errors for the
// same reason (cmd/go/internal/robustio). Scope: the rename in ReplaceContext
// on Windows, and the code that classifies the same errors for reads and
// removals. Remove it when destinations are no longer replaced by a rename, or
// when the replace uses FILE_RENAME_FLAG_POSIX_SEMANTICS, which ignores open
// handles.
func IsTransientReplaceError(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
