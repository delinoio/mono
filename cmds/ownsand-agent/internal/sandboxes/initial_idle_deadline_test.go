// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// startDelayedCreate starts a create whose VM start is held by the fake
// runtime, and returns a function that releases it and waits for the result.
func startDelayedCreate(t *testing.T, e *env, cmd *ownsandv1.CreateSandboxCommand) (finish func() *ownsandv1.SandboxStateEntry) {
	t.Helper()
	e.rt.block = make(chan struct{})
	e.rt.createStarted = make(chan struct{})
	type result struct {
		entry *ownsandv1.SandboxStateEntry
		err   error
	}
	done := make(chan result, 1)
	go func() {
		entry, err := e.m.Create(context.Background(), cmd)
		done <- result{entry, err}
	}()
	select {
	case <-e.rt.createStarted:
	case <-time.After(waitStateTimeout):
		t.Fatal("create did not reach the runtime")
	}
	return func() *ownsandv1.SandboxStateEntry {
		t.Helper()
		close(e.rt.block)
		select {
		case r := <-done:
			if r.err != nil {
				t.Fatalf("create: %v", r.err)
			}
			return r.entry
		case <-time.After(waitStateTimeout):
			t.Fatal("create did not finish")
			return nil
		}
	}
}

// TestCreateKeepsReservationIdleDeadline checks that a create that the VM
// start delays publishes RUNNING with the reservation-based deadline
// (create time plus idle TTL), in the entry and in the saved record, while
// idle expiry never ends the CREATING sandbox, and that later activity still
// renews the deadline from the current time.
func TestCreateKeepsReservationIdleDeadline(t *testing.T) {
	const idle = 10 * time.Minute
	e := newEnv(t)
	cmd := e.createCmd(1, idle, 2*time.Hour)
	reserved := cmd.GetCreateTime().AsTime().Add(idle)
	id := cmd.GetSandboxId()
	finish := startDelayedCreate(t, e, cmd)

	creating := persistedRecord(t, e.st, id)
	if creating.State != ownsandv1.SandboxState_SANDBOX_STATE_CREATING || !creating.IdleDeadline.IsZero() || !creating.InitialIdleDeadline.Equal(reserved) {
		t.Fatalf("CREATING record = %+v, want zero idle deadline and initial deadline %v", creating, reserved)
	}
	// Idle time passes the reservation deadline while the VM still starts:
	// the new field must not make the idle expiry end the CREATING sandbox.
	e.clk.Advance(idle + time.Second)
	e.m.Tick(context.Background(), true)
	if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
		t.Fatalf("state after idle time during create = %v, want CREATING", state)
	}
	entry := finish()
	// The reservation deadline passed at publication: behavior is unchanged.
	if want := e.clk.Now().Add(idle); !entry.GetIdleDeadline().AsTime().Equal(want) {
		t.Fatalf("idle deadline after a passed reservation = %v, want %v", entry.GetIdleDeadline().AsTime(), want)
	}
}

func TestCreateDelayedBeforeIdleDeadlinePublishesReservationDeadline(t *testing.T) {
	const idle = 10 * time.Minute
	e := newEnv(t)
	cmd := e.createCmd(1, idle, 2*time.Hour)
	reserved := cmd.GetCreateTime().AsTime().Add(idle)
	id := cmd.GetSandboxId()
	finish := startDelayedCreate(t, e, cmd)
	e.clk.Advance(3 * time.Minute)
	entry := finish()

	if !entry.GetIdleDeadline().AsTime().Equal(reserved) {
		t.Fatalf("entry idle deadline = %v, want %v (create time + idle TTL)", entry.GetIdleDeadline().AsTime(), reserved)
	}
	saved := persistedRecord(t, e.st, id)
	if !saved.IdleDeadline.Equal(reserved) || !saved.InitialIdleDeadline.IsZero() {
		t.Fatalf("saved record idle = %v initial = %v, want %v and zero", saved.IdleDeadline, saved.InitialIdleDeadline, reserved)
	}
	// An agent restart after publication keeps the deadline.
	e.restart()
	if got := e.m.StateEntry(id).GetIdleDeadline().AsTime(); !got.Equal(reserved) {
		t.Fatalf("idle deadline after restart = %v, want %v", got, reserved)
	}
}

// TestTouchAfterReservationDeadlinePublishRenewsFromNow checks that activity
// after the first RUNNING report renews the deadline from the current time.
func TestTouchAfterReservationDeadlinePublishRenewsFromNow(t *testing.T) {
	const idle = 10 * time.Minute
	e := newEnv(t)
	cmd := e.createCmd(1, idle, 2*time.Hour)
	id := cmd.GetSandboxId()
	finish := startDelayedCreate(t, e, cmd)
	e.clk.Advance(3 * time.Minute)
	finish()
	e.clk.Advance(time.Minute)
	e.m.Touch(id)
	e.m.Tick(context.Background(), true)
	if got, want := e.out.lastEntry(id).GetIdleDeadline().AsTime(), e.clk.Now().Add(idle); !got.Equal(want) {
		t.Fatalf("idle deadline after Touch = %v, want %v", got, want)
	}
}

// TestCreateWithoutCreateTimeUsesCurrentTime checks that a command without a
// create time keeps the now plus idle TTL behavior.
func TestCreateWithoutCreateTimeUsesCurrentTime(t *testing.T) {
	const idle = 10 * time.Minute
	e := newEnv(t)
	cmd := e.createCmd(1, idle, 2*time.Hour)
	cmd.CreateTime = nil
	finish := startDelayedCreate(t, e, cmd)
	e.clk.Advance(3 * time.Minute)
	entry := finish()
	if want := e.clk.Now().Add(idle); !entry.GetIdleDeadline().AsTime().Equal(want) {
		t.Fatalf("idle deadline = %v, want %v", entry.GetIdleDeadline().AsTime(), want)
	}
}
