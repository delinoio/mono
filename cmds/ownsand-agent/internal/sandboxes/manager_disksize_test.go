// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestCreateReportsRequestedAndMinimumDiskSize checks that a runtime rejection
// for an undersized disk reaches the command result as a failed precondition
// that names both sizes and nothing else, and that the usual failed-create
// handling still runs.
func TestCreateReportsRequestedAndMinimumDiskSize(t *testing.T) {
	t.Parallel()
	for _, kind := range []vmruntime.DiskSizeKind{vmruntime.DiskSizeWindows, vmruntime.DiskSizeLinuxBase, vmruntime.DiskSizeSnapshot} {
		t.Run(fmt.Sprint(kind), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			cmd := e.createCmd(1, time.Hour, time.Hour)
			id := cmd.GetSandboxId()
			// The wrapping carries a host path that must not reach the result.
			e.rt.createErr = fmt.Errorf(`copy "C:\secret\disk.vhdx": %w`,
				&vmruntime.DiskSizeError{Kind: kind, RequestedGiB: 8, RequiredGiB: 32})
			e.rt.retainFailedCreate(id)

			entry, err := e.m.Create(context.Background(), cmd)
			var commandErr *CommandError
			if !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
				t.Fatalf("create error = %v, want FAILED_PRECONDITION", err)
			}
			const want = "the sandbox disk needs at least 32 GiB, not the requested 8 GiB"
			if commandErr.Message != want {
				t.Fatalf("message = %q, want %q", commandErr.Message, want)
			}
			if entry.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
				t.Fatalf("end reason = %v, want CREATE_FAILED", entry.GetEndReason())
			}
			if got := e.pendingCleanups(); got != 1 {
				t.Fatalf("pending clean-ups = %d, want 1", got)
			}
		})
	}
}

// TestCreateKeepsLinuxBaseImageLookupCauseInLogOnly checks that a base image
// lookup failure that is not an absent image reaches the agent log with its
// cause, while the command result stays a generic internal failure without the
// host path.
func TestCreateKeepsLinuxBaseImageLookupCauseInLogOnly(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	e := newEnvWithLogger(t, slog.New(slog.NewTextHandler(logs, nil)))
	cmd := e.createCmd(1, time.Hour, time.Hour)
	e.rt.createErr = fmt.Errorf("the Linux base image lookup failed: %w",
		&fs.PathError{Op: "stat", Path: "/secret/rootfs.ext4", Err: errors.New("too many levels of symbolic links")})

	_, err := e.m.Create(context.Background(), cmd)
	var commandErr *CommandError
	if !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("create error = %v, want INTERNAL", err)
	}
	if commandErr.Message != "sandbox VM could not start" {
		t.Fatalf("message = %q, want the generic message", commandErr.Message)
	}
	if strings.Contains(commandErr.Message, "/secret") {
		t.Fatalf("message %q carries a host path", commandErr.Message)
	}
	for _, want := range []string{"sandbox create failed", "lookup failed", "too many levels of symbolic links"} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("log %q lacks %q", logs.String(), want)
		}
	}
}
