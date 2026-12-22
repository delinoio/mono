// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestCheckUndersizedDiskRejection(t *testing.T) {
	t.Parallel()

	failed := &ownsandv1.SandboxStateEntry{
		State:     ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
		EndReason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED,
	}
	const diskMessage = "the sandbox disk needs at least 32 GiB, not the requested 1 GiB"
	precondition := &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, Message: diskMessage}
	// The manager reports FAILED_PRECONDITION for any unsupported-runtime
	// failure, so a precondition without the disk-size reason must not pass.
	unrelatedPrecondition := &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, Message: "sandbox VM could not start"}
	for _, tc := range []struct {
		name      string
		entry     *ownsandv1.SandboxStateEntry
		err       error
		requested int64
		required  int64
		ok        bool
	}{
		{name: "typed precondition with a failed record and unknown minimum", entry: failed, err: precondition, requested: 1, ok: true},
		{name: "typed precondition with the known minimum", entry: failed, err: precondition, requested: 1, required: 32, ok: true},
		{name: "wrapped precondition", entry: failed, err: errors.Join(errors.New("context"), precondition), requested: 1, ok: true},
		{name: "unrelated precondition with a failed record", entry: failed, err: unrelatedPrecondition, requested: 1},
		{name: "unrelated precondition with a known minimum", entry: failed, err: unrelatedPrecondition, requested: 1, required: 32},
		{name: "disk-size message for another requested size", entry: failed, err: precondition, requested: 2},
		{name: "disk-size message for another minimum", entry: failed, err: precondition, requested: 1, required: 13},
		{name: "disk-size message with extra text", entry: failed, err: &sandboxes.CommandError{
			Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, Message: diskMessage + " at C:\\vms",
		}, requested: 1},
		{name: "disk-size message without a minimum", entry: failed, err: &sandboxes.CommandError{
			Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, Message: "the sandbox disk needs at least  GiB, not the requested 1 GiB",
		}, requested: 1},
		{name: "disk-size message with another code", entry: failed, err: &sandboxes.CommandError{
			Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: diskMessage,
		}, requested: 1},
		{name: "unrelated create failure", entry: failed, err: &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "sandbox VM could not start"}, requested: 1},
		{name: "plain error with a failed record", entry: failed, err: errors.New("disk too small"), requested: 1},
		{name: "no error", entry: failed, requested: 1},
		{name: "running record", entry: &ownsandv1.SandboxStateEntry{State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING}, err: precondition, requested: 1},
		{name: "another end reason", entry: &ownsandv1.SandboxStateEntry{
			State:     ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
			EndReason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED,
		}, err: precondition, requested: 1},
		{name: "no record", err: precondition, requested: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := checkUndersizedDiskRejection(tc.entry, tc.err, tc.requested, tc.required); (err == nil) != tc.ok {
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
	// A dangling symlink is still an entry in the VMs directory: stat reports
	// it as missing, lstat does not. Creating a symlink needs a privilege on
	// Windows, so the case is skipped there when it is not granted.
	dangling := os.Symlink(filepath.Join(vmsDir, "no-such-target"), filepath.Join(vmsDir, "dangling")) == nil
	for _, tc := range []struct {
		name    string
		id      string
		ok      bool
		symlink bool
	}{
		{name: "missing directory", id: "missing", ok: true},
		{name: "existing directory", id: "present"},
		{name: "dangling symlink", id: "dangling", symlink: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.symlink && !dangling {
				t.Skip("cannot create a symlink in this environment")
			}
			if err := checkVMDirAbsent(vmsDir, tc.id); (err == nil) != tc.ok {
				t.Fatalf("checkVMDirAbsent() = %v, want success %v", err, tc.ok)
			}
		})
	}
	// An lstat error that is not "does not exist" is not proof of removal. It is
	// injected because no real path gives such an error on every OS.
	t.Run("lstat error that is not a missing path", func(t *testing.T) {
		t.Parallel()
		denied := func(name string) (os.FileInfo, error) {
			return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrPermission}
		}
		if err := checkVMDirAbsentWith(denied, vmsDir, "missing"); err == nil || !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("checkVMDirAbsentWith() = %v, want an error that wraps %v", err, fs.ErrPermission)
		}
	})
}

// recordingReporter records the cleanups and errors of a test.
type recordingReporter struct {
	cleanups []func()
	errors   []string
}

func (r *recordingReporter) Helper()          {}
func (r *recordingReporter) Cleanup(f func()) { r.cleanups = append(r.cleanups, f) }
func (r *recordingReporter) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

func TestCloseRuntimeAtCleanup(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		earlier  []string
		closeErr error
		want     []string
	}{
		{name: "successful close"},
		{name: "failed close", closeErr: errors.New("directory in use"), want: []string{"close the runtime: directory in use"}},
		{
			name:     "failed close after an earlier failure",
			earlier:  []string{"exec failed"},
			closeErr: errors.New("directory in use"),
			want:     []string{"exec failed", "close the runtime: directory in use"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reporter := &recordingReporter{errors: slices.Clone(tc.earlier)}
			closed := 0
			closeRuntimeAtCleanup(reporter, closerFunc(func() error {
				closed++
				return tc.closeErr
			}))
			if closed != 0 || len(reporter.cleanups) != 1 {
				t.Fatalf("%d closes and %d cleanups before the test ended, want 0 and 1", closed, len(reporter.cleanups))
			}
			reporter.cleanups[0]()
			if closed != 1 || !slices.Equal(reporter.errors, tc.want) {
				t.Fatalf("%d closes with errors %q, want 1 with %q", closed, reporter.errors, tc.want)
			}
		})
	}
}

func TestCheckOutboundWindowsRejection(t *testing.T) {
	t.Parallel()

	const reason = "Windows sandboxes run only with network mode NONE in this version"
	rejection := fmt.Errorf("%w: %s", vmruntime.ErrUnsupported, reason)
	for _, tc := range []struct {
		name string
		vm   vmruntime.VM
		err  error
		ok   bool
	}{
		{name: "network-mode rejection", err: rejection, ok: true},
		{name: "successful create"},
		{name: "VM with the rejection", vm: struct{ vmruntime.VM }{}, err: rejection},
		{name: "another unsupported failure", err: fmt.Errorf("%w: the Host Compute Service is not available", vmruntime.ErrUnsupported)},
		{name: "disk size rejection", err: &vmruntime.DiskSizeError{RequiredGiB: 32, RequestedGiB: 1}},
		{name: "ordinary startup failure", err: errors.New("hcsrt: start the compute system")},
		{name: "same text without ErrUnsupported", err: errors.New(rejection.Error())},
		{name: "manager error", err: &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, Message: "sandbox VM could not start"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := checkOutboundWindowsRejection(tc.vm, tc.err); (err == nil) != tc.ok {
				t.Fatalf("checkOutboundWindowsRejection() = %v, want success %v", err, tc.ok)
			}
		})
	}
}
