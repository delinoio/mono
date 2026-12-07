// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"fmt"
	"strings"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// The probes in this file hold checks of the opt-in darwin integration tests
// that do not need a VM, so they run on every host.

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
