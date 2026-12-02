// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestCheckUndersizedDiskRejection(t *testing.T) {
	t.Parallel()

	failed := &ownsandv1.SandboxStateEntry{
		State:     ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
		EndReason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED,
	}
	precondition := &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, Message: "the sandbox disk needs at least 32 GiB, not the requested 1 GiB"}
	for _, tc := range []struct {
		name  string
		entry *ownsandv1.SandboxStateEntry
		err   error
		ok    bool
	}{
		{name: "typed precondition with a failed record", entry: failed, err: precondition, ok: true},
		{name: "wrapped precondition", entry: failed, err: errors.Join(errors.New("context"), precondition), ok: true},
		{name: "unrelated create failure", entry: failed, err: &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "sandbox VM could not start"}},
		{name: "plain error with a failed record", entry: failed, err: errors.New("disk too small")},
		{name: "no error", entry: failed},
		{name: "running record", entry: &ownsandv1.SandboxStateEntry{State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING}, err: precondition},
		{name: "another end reason", entry: &ownsandv1.SandboxStateEntry{
			State:     ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
			EndReason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED,
		}, err: precondition},
		{name: "no record", err: precondition},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := checkUndersizedDiskRejection(tc.entry, tc.err); (err == nil) != tc.ok {
				t.Fatalf("checkUndersizedDiskRejection() = %v, want success %v", err, tc.ok)
			}
		})
	}
}

func TestCheckVMDirAbsent(t *testing.T) {
	t.Parallel()

	vmsDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(vmsDir, "present"), 0o700); err != nil {
		t.Fatal(err)
	}
	// A regular file in place of the VMs directory makes the stat fail with
	// an error that is not "does not exist".
	blocker := filepath.Join(vmsDir, "blocker")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		vmsDir string
		id     string
		ok     bool
	}{
		{name: "missing directory", vmsDir: vmsDir, id: "missing", ok: true},
		{name: "existing directory", vmsDir: vmsDir, id: "present"},
		{name: "stat error that is not a missing path", vmsDir: blocker, id: "child"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := checkVMDirAbsent(tc.vmsDir, tc.id); (err == nil) != tc.ok {
				t.Fatalf("checkVMDirAbsent() = %v, want success %v", err, tc.ok)
			}
		})
	}
}
