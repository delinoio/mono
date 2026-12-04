// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// exitMode selects how the fake VM reports its exit while a snapshot runs.
type exitMode int

const (
	// exitNone leaves both exit signals open: the VM is alive.
	exitNone exitMode = iota
	// exitNative delivers the native HCS exit signal before the runtime
	// watcher forwarded it to VM.Exited().
	exitNative
	// exitForwarded closes VM.Exited(), as the runtime watcher does after it
	// confirmed the exit.
	exitForwarded
)

// TestSnapshotSourceStateAfterFailedResume checks the paused-source outcome
// that Runtime.Snapshot returns for a failed snapshot. The fake HCS pause and
// resume calls need no Hyper-V VM.
func TestSnapshotSourceStateAfterFailedResume(t *testing.T) {
	resumeErr := errors.New("hcs: resume rejected")
	for _, tc := range []struct {
		name         string
		exit         exitMode
		captureFails bool
		resumeFails  bool
		wasPaused    bool
		wantState    ownsandv1.SandboxState
		wantResumes  int32
	}{
		{"live source, resume fails", exitNone, false, true, false, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 1},
		{"live source, capture and resume fail", exitNone, true, true, false, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 1},
		{"native exit before forwarding, resume fails", exitNative, false, true, false, ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED, 1},
		{"forwarded exit, resume fails", exitForwarded, false, true, false, ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED, 1},
		{"native exit, capture and resume fail", exitNative, true, true, false, ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED, 1},
		{"forwarded exit, capture and resume fail", exitForwarded, true, true, false, ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED, 1},
		{"already paused source, capture fails", exitNone, true, false, true, ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, v, calls := newPauseTestRuntime(t, tc.wasPaused, func(context.Context, *vm) error { return nil })
			v.dir = t.TempDir()
			if !tc.captureFails {
				if err := os.WriteFile(filepath.Join(v.dir, diskFile), []byte("disk"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// The exit is delivered while the VM is paused for the capture,
			// before the resume fails.
			v.sys.resumeFn = func(time.Time) error {
				calls.resume.Add(1)
				switch tc.exit {
				case exitNative:
					v.sys.markExited()
				case exitForwarded:
					v.markExited()
				}
				if tc.resumeFails {
					return resumeErr
				}
				return nil
			}

			info, err := r.Snapshot(t.Context(), v, filepath.Join(t.TempDir(), "snap"))
			if info.SourceState != tc.wantState {
				t.Errorf("SourceState = %v, want %v", info.SourceState, tc.wantState)
			}
			if got := calls.resume.Load(); got != tc.wantResumes {
				t.Errorf("resume made %d native calls, want %d", got, tc.wantResumes)
			}
			if wantErr := tc.captureFails || tc.resumeFails; wantErr != (err != nil) {
				t.Fatalf("Snapshot error = %v, want an error: %v", err, wantErr)
			}
			if tc.resumeFails != errors.Is(err, resumeErr) {
				t.Errorf("resume error identity: err = %v, resumeFails = %v", err, tc.resumeFails)
			}
			if tc.captureFails && tc.resumeFails {
				// The capture error stays primary and the resume error is
				// added as diagnostic context.
				joined := joinedErrors(err)
				if len(joined) != 2 || errors.Is(joined[0], resumeErr) || !errors.Is(joined[1], resumeErr) {
					t.Errorf("Snapshot = %v, want the capture error first and the resume error second", err)
				}
			}
		})
	}
}

// joinedErrors returns the errors that errors.Join combined, or err itself.
func joinedErrors(err error) []error {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		return j.Unwrap()
	}
	return []error{err}
}
