// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// The probes in this file hold the decisions of the opt-in darwin integration
// tests that do not need a VM, so they run on every host.

// minMemoryStateMacOSMajor is the first macOS release whose
// Virtualization.framework saves and restores the machine state of a VM.
const minMemoryStateMacOSMajor = 14

// checkLifecycleEntry checks the entry that a pause or resume command
// returned. A no-op command returns an error-free result with no entry or with
// the previous state, so the entry state is part of the pass condition. The
// error text names the operation, the returned state and the command error.
func checkLifecycleEntry(op string, want ownsandv1.SandboxState, entry *ownsandv1.SandboxStateEntry, err error) error {
	if err != nil {
		return fmt.Errorf("%s: returned state %v, want %v, error: %w", op, entry.GetState(), want, err)
	}
	if entry == nil {
		return fmt.Errorf("%s: returned no entry, want state %v", op, want)
	}
	if entry.GetState() != want {
		return fmt.Errorf("%s: returned state %v, want %v", op, entry.GetState(), want)
	}
	return nil
}

// memoryCapture is the memory-state expectation of a host for a snapshot of a
// NONE sandbox, which every snapshot source of the integration tests is.
type memoryCapture struct {
	// Expected reports that the host saves the machine state at a snapshot, so
	// the memory-specific checks must run.
	Expected bool
	// Reason explains a host that does not save it.
	Reason string
}

// expectMemoryCapture decides from the host, not from the snapshot, whether
// the memory-specific checks apply. A snapshot that records no memory state on
// a host that saves it is a fixture failure: the native save failed and the
// runtime fell back to a disk-only snapshot, which would otherwise turn every
// memory-specific check into a silent skip. buildSupportsMemoryState is the
// runtime's memoryStateSupported (Apple silicon) and macOSVersion the host's
// product version, for example "14.5".
func expectMemoryCapture(buildSupportsMemoryState bool, macOSVersion string, snapshotID string, hasMemoryState bool) (memoryCapture, error) {
	if !buildSupportsMemoryState {
		return memoryCapture{Reason: "this build saves no machine state (Intel host)"}, nil
	}
	major, _, _ := strings.Cut(macOSVersion, ".")
	n, err := strconv.Atoi(major)
	if err != nil {
		return memoryCapture{}, fmt.Errorf("cannot read the macOS major version from %q to decide memory-state eligibility: %w", macOSVersion, err)
	}
	if n < minMemoryStateMacOSMajor {
		return memoryCapture{Reason: fmt.Sprintf("macOS %s saves no machine state (needs macOS %d or later)", macOSVersion, minMemoryStateMacOSMajor)}, nil
	}
	if !hasMemoryState {
		return memoryCapture{Expected: true}, fmt.Errorf(
			"fixture failure: snapshot %s has no memory state although the host saves it (macOS %s, Apple silicon, NONE network); "+
				"the native machine-state save failed and the snapshot fell back to disk only, so the memory-state checks would be skipped",
			snapshotID, macOSVersion)
	}
	return memoryCapture{Expected: true}, nil
}

func TestCheckLifecycleEntryProbe(t *testing.T) {
	t.Parallel()
	paused := &ownsandv1.SandboxStateEntry{State: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED}
	running := &ownsandv1.SandboxStateEntry{State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING}
	tests := []struct {
		name    string
		op      string
		want    ownsandv1.SandboxState
		entry   *ownsandv1.SandboxStateEntry
		err     error
		wantErr []string
	}{
		{name: "pause paused", op: "pause", want: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, entry: paused},
		{name: "resume running", op: "resume", want: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, entry: running},
		{
			name: "pause returns no entry", op: "pause", want: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED,
			wantErr: []string{"pause", "no entry", "SANDBOX_STATE_PAUSED"},
		},
		{
			name: "pause returns running", op: "pause", want: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, entry: running,
			wantErr: []string{"pause", "returned state SANDBOX_STATE_RUNNING", "want SANDBOX_STATE_PAUSED"},
		},
		{
			name: "resume returns paused", op: "resume", want: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, entry: paused,
			wantErr: []string{"resume", "returned state SANDBOX_STATE_PAUSED", "want SANDBOX_STATE_RUNNING"},
		},
		{
			name: "resume returns no entry", op: "resume", want: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING,
			wantErr: []string{"resume", "no entry", "SANDBOX_STATE_RUNNING"},
		},
		{
			name: "command error", op: "final pause", want: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, entry: running, err: fmt.Errorf("boom"),
			wantErr: []string{"final pause", "returned state SANDBOX_STATE_RUNNING", "error: boom"},
		},
		{
			name: "command error without entry", op: "pause", want: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, err: fmt.Errorf("boom"),
			wantErr: []string{"pause", "error: boom"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := checkLifecycleEntry(tt.op, tt.want, tt.entry, tt.err)
			if len(tt.wantErr) == 0 {
				if err != nil {
					t.Fatalf("lifecycle check failed: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("lifecycle check passed, want an error containing %q", tt.wantErr)
			}
			for _, part := range tt.wantErr {
				if !strings.Contains(err.Error(), part) {
					t.Fatalf("lifecycle check error %q lacks %q", err, part)
				}
			}
		})
	}
}

func TestExpectMemoryCaptureProbe(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		supportedHost bool
		version       string
		hasMemory     bool
		want          bool
		wantReason    string
		wantErr       string
	}{
		{name: "eligible with memory state", supportedHost: true, version: "14.5", hasMemory: true, want: true},
		{name: "eligible newer major", supportedHost: true, version: "26.0.1", hasMemory: true, want: true},
		{name: "eligible without memory state", supportedHost: true, version: "14.0", want: true, wantErr: "fixture failure"},
		{name: "eligible without memory state names the snapshot", supportedHost: true, version: "15.1", want: true, wantErr: "snapshot snap-1 has no memory state"},
		{name: "macOS before 14 skips", supportedHost: true, version: "13.6.7", wantReason: "needs macOS 14 or later"},
		{name: "macOS before 14 tolerates memory state", supportedHost: true, version: "13.6", hasMemory: true, wantReason: "needs macOS 14 or later"},
		{name: "Intel build skips", supportedHost: false, version: "14.5", wantReason: "Intel host"},
		{name: "Intel build skips without version", supportedHost: false, wantReason: "Intel host"},
		{name: "unreadable version", supportedHost: true, version: "", wantErr: "cannot read the macOS major version"},
		{name: "non-numeric version", supportedHost: true, version: "sonoma", wantErr: "cannot read the macOS major version"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := expectMemoryCapture(tt.supportedHost, tt.version, "snap-1", tt.hasMemory)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("expectation failed: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("expectation error = %v, want %q", err, tt.wantErr)
			}
			if got.Expected != tt.want {
				t.Fatalf("expected = %t, want %t", got.Expected, tt.want)
			}
			if tt.wantReason != "" && !strings.Contains(got.Reason, tt.wantReason) {
				t.Fatalf("reason %q lacks %q", got.Reason, tt.wantReason)
			}
			if got.Expected && got.Reason != "" {
				t.Fatalf("eligible host reports skip reason %q", got.Reason)
			}
		})
	}
}
