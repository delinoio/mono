// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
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
	t.Parallel()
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
			if tc.wasPaused {
				v.freeze = diskFreeze{Generation: 1, Pending: true, Held: true}
			}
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
			joined := joinedErrors(err)
			switch {
			case tc.captureFails && tc.resumeFails:
				// The capture error stays primary and the resume error is
				// added as diagnostic context.
				if len(joined) != 2 || errors.Is(joined[0], resumeErr) || !errors.Is(joined[1], resumeErr) {
					t.Errorf("Snapshot = %v, want the capture error first and the resume error second", err)
				}
			case tc.resumeFails:
				// A resume-only failure must be the only component: errors.Is
				// alone also passes when an unexpected capture error is joined
				// to the resume error.
				if len(joined) != 1 || !errors.Is(joined[0], resumeErr) {
					t.Errorf("Snapshot = %v, want exactly one error component, the resume error", err)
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

// TestSnapshotUncertainTransitionOutcome checks the SnapshotInfo that
// Runtime.Snapshot returns when the HCS wait for the pause or the resume of
// the snapshot timed out.
func TestSnapshotUncertainTransitionOutcome(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		pauseFail bool
		wantInfo  vmruntime.SnapshotInfo
	}{
		{"pause wait timeout", true, vmruntime.SnapshotInfo{SourceStateUncertain: true}},
		{"resume wait timeout", false, vmruntime.SnapshotInfo{SourceState: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, SourceStateUncertain: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { return nil })
			v.dir = t.TempDir()
			if err := os.WriteFile(filepath.Join(v.dir, diskFile), []byte("disk"), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.pauseFail {
				v.sys.pauseFn = func(time.Time) error { calls.pause.Add(1); return uncertainTimeout }
			} else {
				v.sys.resumeFn = func(time.Time) error { calls.resume.Add(1); return uncertainTimeout }
			}
			info, err := r.Snapshot(t.Context(), v, filepath.Join(t.TempDir(), "snap"))
			if !errors.Is(err, vmruntime.ErrStateUncertain) {
				t.Fatalf("Snapshot error = %v, want ErrStateUncertain", err)
			}
			if !reflect.DeepEqual(info, tc.wantInfo) {
				t.Fatalf("info = %+v, want %+v", info, tc.wantInfo)
			}
		})
	}
	t.Run("exited source is not reported", func(t *testing.T) {
		r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { return nil })
		v.dir = t.TempDir()
		if err := os.WriteFile(filepath.Join(v.dir, diskFile), []byte("disk"), 0o600); err != nil {
			t.Fatal(err)
		}
		v.sys.resumeFn = func(time.Time) error { calls.resume.Add(1); v.markExited(); return uncertainTimeout }
		info, err := r.Snapshot(t.Context(), v, filepath.Join(t.TempDir(), "snap"))
		if !errors.Is(err, vmruntime.ErrStateUncertain) || !reflect.DeepEqual(info, vmruntime.SnapshotInfo{}) {
			t.Fatalf("info = %+v, error = %v; want an empty outcome for an exited source", info, err)
		}
	})
}

// TestSnapshotReconcilesLiveStateBeforeReadingThePausedRecord checks that a
// stale paused record does not decide the snapshot after an unconfirmed
// transition.
func TestSnapshotReconcilesLiveStateBeforeReadingThePausedRecord(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		recorded    bool
		live        string
		wantPauses  int32
		wantResumes int32
		wantPaused  bool
	}{
		// The record says running, but an earlier pause took effect: the
		// source is captured as it is and stays paused.
		{"paused source recorded running", false, hcsStatePaused, 0, 0, true},
		// The record says paused, but an earlier resume took effect: the
		// capture pauses the running source and resumes it.
		{"running source recorded paused", true, hcsStateRunning, 1, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, v, calls := newPauseTestRuntime(t, tc.recorded, func(context.Context, *vm) error { return nil })
			v.dir = t.TempDir()
			if err := os.WriteFile(filepath.Join(v.dir, diskFile), []byte("disk"), 0o600); err != nil {
				t.Fatal(err)
			}
			v.freeze = diskFreeze{Generation: 1, Pending: true, Held: true}
			v.stateUncertain = true
			liveState(v, tc.live, nil)
			if _, err := r.Snapshot(t.Context(), v, filepath.Join(t.TempDir(), "snap")); err != nil {
				t.Fatalf("Snapshot = %v", err)
			}
			if calls.pause.Load() != tc.wantPauses || calls.resume.Load() != tc.wantResumes {
				t.Fatalf("pauses = %d, resumes = %d; want %d, %d", calls.pause.Load(), calls.resume.Load(), tc.wantPauses, tc.wantResumes)
			}
			if pausedFlag(v) != tc.wantPaused || uncertainFlag(v) {
				t.Fatalf("paused = %v, uncertain = %v; want %v and confirmed", pausedFlag(v), uncertainFlag(v), tc.wantPaused)
			}
		})
	}
	t.Run("unreadable live state", func(t *testing.T) {
		r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { return nil })
		v.dir = t.TempDir()
		v.stateUncertain = true
		liveState(v, "", errors.New("hcs: query failed"))
		info, err := r.Snapshot(t.Context(), v, filepath.Join(t.TempDir(), "snap"))
		if !errors.Is(err, vmruntime.ErrStateUncertain) || !info.SourceStateUncertain || calls.pause.Load() != 0 {
			t.Fatalf("info = %+v, error = %v, pauses = %d; want an uncertain outcome and no pause", info, err, calls.pause.Load())
		}
	})
}
