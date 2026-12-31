// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// longAfterMaxTTL is longer than the largest max_ttl (7 days).
const longAfterMaxTTL = 60 * 24 * time.Hour

// createCmdWithoutMaxTTL is a create command of a sandbox without a maximum
// lifetime: it carries neither max_ttl nor max_deadline.
func (e *env) createCmdWithoutMaxTTL(idle time.Duration) *ownsandv1.CreateSandboxCommand {
	e.t.Helper()
	cmd := e.createCmd(1, idle, idle)
	cmd.MaxTtl, cmd.MaxDeadline = nil, nil
	return cmd
}

func (e *env) createWithoutMaxTTL(idle time.Duration) string {
	e.t.Helper()
	entry, err := e.m.Create(context.Background(), e.createCmdWithoutMaxTTL(idle))
	if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		e.t.Fatalf("create without max_ttl = %v, %v, want RUNNING", entry, err)
	}
	return entry.GetSandboxId()
}

func (e *env) requireEnd(id string, state ownsandv1.SandboxState, reason ownsandv1.SandboxEndReason) {
	e.t.Helper()
	waitState(e.t, e.m, id, state)
	if got := endReason(e.m, id); got != reason {
		e.t.Fatalf("end reason %v, want %v", got, reason)
	}
}

func (e *env) requireState(id string, want ownsandv1.SandboxState) {
	e.t.Helper()
	if got, _ := e.m.State(id); got != want {
		e.t.Fatalf("state %v, want %v", got, want)
	}
}

func TestValidateCreateWithoutMaxTTL(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const week = 7 * 24 * time.Hour
	for _, tc := range []struct {
		name   string
		change func(*ownsandv1.CreateSandboxCommand)
		valid  bool
	}{
		{"no maximum lifetime", func(*ownsandv1.CreateSandboxCommand) {}, true},
		{"idle_ttl of 7 days", func(c *ownsandv1.CreateSandboxCommand) { c.IdleTtl = durationpb.New(week) }, true},
		{"idle_ttl over 7 days", func(c *ownsandv1.CreateSandboxCommand) { c.IdleTtl = durationpb.New(week + time.Nanosecond) }, false},
		{"no idle_ttl", func(c *ownsandv1.CreateSandboxCommand) { c.IdleTtl = nil }, false},
		{"max_deadline without max_ttl", func(c *ownsandv1.CreateSandboxCommand) { c.MaxDeadline = timestamppb.New(e.clk.Now().Add(week)) }, false},
		{"max_ttl without max_deadline", func(c *ownsandv1.CreateSandboxCommand) { c.MaxTtl = durationpb.New(week) }, false},
	} {
		cmd := e.createCmdWithoutMaxTTL(time.Hour)
		tc.change(cmd)
		if err := validateCreate(cmd); (err == nil) != tc.valid {
			t.Errorf("%s: %v, want valid=%v", tc.name, err, tc.valid)
		}
	}
}

// TestNoMaxTTLEndsOnlyByIdleTTL checks the local TTL enforcement of sandboxes
// without a maximum deadline while the agent is disconnected.
func TestNoMaxTTLEndsOnlyByIdleTTL(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	busy := e.createWithoutMaxTTL(10 * time.Minute)
	paused := e.createWithoutMaxTTL(10 * time.Minute)
	idle := e.createWithoutMaxTTL(10 * time.Minute)
	for _, id := range []string{busy, paused, idle} {
		if rec := persistedRecord(t, e.st, id); !rec.MaxDeadline.IsZero() {
			t.Fatalf("saved max_deadline = %v, want none", rec.MaxDeadline)
		}
	}
	if _, err := e.m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: paused}); err != nil {
		t.Fatal(err)
	}
	e.ex.mu.Lock()
	e.ex.running[busy] = true
	e.ex.mu.Unlock()
	e.m.SetOutbox(nil)

	e.clk.Advance(10*time.Minute - time.Nanosecond)
	e.tickAndWait()
	e.requireState(idle, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	e.clk.Advance(time.Nanosecond)
	e.tickAndWait()
	e.requireEnd(idle, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED)

	e.clk.Advance(longAfterMaxTTL)
	e.tickAndWait()
	e.requireState(busy, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	e.requireState(paused, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)

	// The idle clock restarts at the resume and after the last exec.
	if entry, err := e.m.Resume(t.Context(), &ownsandv1.ResumeSandboxCommand{SandboxId: paused}); err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("resume = %v, %v, want RUNNING", entry, err)
	}
	e.ex.mu.Lock()
	e.ex.running[busy] = false
	e.ex.mu.Unlock()
	e.clk.Advance(10 * time.Minute)
	e.tickAndWait()
	for _, id := range []string{busy, paused} {
		e.requireEnd(id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED)
	}
}

// TestNoMaxTTLRestart checks which end a restart records when no maximum
// deadline can take precedence over the lost VM.
func TestNoMaxTTLRestart(t *testing.T) {
	t.Parallel()
	const (
		deleted = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
		failed  = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
		idleTTL = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED
		lost    = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
	)
	for _, tc := range []struct {
		name   string
		pause  bool
		wait   time.Duration
		state  ownsandv1.SandboxState
		reason ownsandv1.SandboxEndReason
	}{
		{"idle deadline passed", false, longAfterMaxTTL, deleted, idleTTL},
		{"idle deadline ahead", false, time.Minute, failed, lost},
		{"paused", true, longAfterMaxTTL, failed, lost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id := e.createWithoutMaxTTL(10 * time.Minute)
			if tc.pause {
				if _, err := e.m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil {
					t.Fatal(err)
				}
			}
			e.rt = newFakeRuntime(t)
			e.clk.Advance(tc.wait)
			e.restart()
			e.requireEnd(id, tc.state, tc.reason)
		})
	}
}

// TestNoMaxTTLSnapshot checks that a snapshot of an old sandbox without a
// maximum deadline publishes, and that ticks during the capture do not end the
// sandbox.
func TestNoMaxTTLSnapshot(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.createWithoutMaxTTL(time.Hour)
	e.ex.mu.Lock()
	e.ex.running[id] = true
	e.ex.mu.Unlock()
	e.clk.Advance(longAfterMaxTTL)
	e.tickAndWait()
	snapID, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	release, done := startBlockedCapture(t, e, id, snapID)
	e.clk.Advance(longAfterMaxTTL)
	e.m.Tick(t.Context(), false)
	release()
	result := <-done
	if result.err != nil || result.entry.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("snapshot = %v, %v, want READY", result.entry, result.err)
	}
	e.requireState(id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
}

// TestNoMaxTTLRetriesFailedEndOfUnstartedSandbox checks that a failed end of a
// sandbox that has neither a maximum nor an idle deadline gets due again.
func TestNoMaxTTLRetriesFailedEndOfUnstartedSandbox(t *testing.T) {
	t.Parallel()
	now := time.Now()
	const (
		caller       = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER
		createFailed = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED
		none         = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED
		creating     = ownsandv1.SandboxState_SANDBOX_STATE_CREATING
		deleting     = ownsandv1.SandboxState_SANDBOX_STATE_DELETING
	)
	for _, tc := range []struct {
		name   string
		state  ownsandv1.SandboxState
		reason ownsandv1.SandboxEndReason
		age    time.Duration
		want   ownsandv1.SandboxEndReason
	}{
		{"failed create before the idle TTL", deleting, createFailed, time.Hour - time.Nanosecond, none},
		{"failed create after the idle TTL", deleting, createFailed, time.Hour, createFailed},
		{"caller delete after the idle TTL", deleting, caller, time.Hour, caller},
		{"slow create", creating, none, longAfterMaxTTL, none},
	} {
		rec := Record{State: tc.state, EndReason: tc.reason, CreateTime: now.Add(-tc.age), IdleTTL: time.Hour}
		if got := rec.endReasonAt(now); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
