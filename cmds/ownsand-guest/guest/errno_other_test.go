// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package guest

import (
	"fmt"
	"os"
	"syscall"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestErrnoMappingOnUnix checks that the POSIX errors keep their mapping.
func TestErrnoMappingOnUnix(t *testing.T) {
	t.Parallel()
	disk := fsError("write", &os.PathError{Op: "write", Path: "/secret", Err: syscall.ENOSPC})
	if disk.code != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED || disk.msg != "write: no space left on the guest disk" {
		t.Fatalf("ENOSPC: %v %q", disk.code, disk.msg)
	}
	for _, wrapped := range []error{
		&os.PathError{Op: "write", Path: "/secret", Err: syscall.EDQUOT},
		fmt.Errorf("stage: %w", &os.PathError{Op: "write", Path: "/secret", Err: syscall.EDQUOT}),
	} {
		quota := fsError("write", wrapped)
		if quota.code != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED || quota.msg != "write: disk quota exceeded on the guest disk" {
			t.Fatalf("EDQUOT: %v %q", quota.code, quota.msg)
		}
	}
	other := fsError("write", &os.PathError{Op: "write", Path: "/secret", Err: syscall.EIO})
	if other.code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL || other.msg != "write: file system error" {
		t.Fatalf("EIO: %v %q", other.code, other.msg)
	}
	cases := []struct {
		errno  syscall.Errno
		reason ownsandv1.ExecFailureReason
	}{
		{syscall.ENOEXEC, ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PERMISSION_DENIED},
		{syscall.EAGAIN, ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_RESOURCE_EXHAUSTED},
		{syscall.ENOMEM, ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_RESOURCE_EXHAUSTED},
	}
	for _, tc := range cases {
		err := fmt.Errorf("fork/exec: %w", &os.PathError{Op: "fork/exec", Path: "/p", Err: tc.errno})
		if got := startFailureIn(err, "").GetFailed().GetReason(); got != tc.reason {
			t.Fatalf("%v: got %v, want %v", tc.errno, got, tc.reason)
		}
	}
}
