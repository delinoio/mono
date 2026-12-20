// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
)

// The tests in this file cover the isolation level of the billing write
// transaction (docs/servers-ownsand-api-foundation.md#storage): the write waits
// for the sandbox row lock before it checks the billing phase, so it must read
// the phase in a statement snapshot that starts after the wait, whatever the
// PostgreSQL session default is.

// useRepeatableReadSessionDefault makes every new connection of the test
// database start its transactions at REPEATABLE READ, and replaces the pooled
// connections so the service uses that default. The default is set on the
// database, which belongs to this test only.
func useRepeatableReadSessionDefault(t *testing.T, f *staleFixture) {
	t.Helper()
	ctx := t.Context()
	var name string
	if err := f.env.DB.Pool.QueryRow(ctx, `SELECT current_database()`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	// ALTER DATABASE takes an identifier, which cannot be a bind parameter.
	quoted := `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
	if _, err := f.env.DB.Pool.Exec(ctx, `ALTER DATABASE `+quoted+` SET default_transaction_isolation = 'repeatable read'`); err != nil {
		t.Fatalf("set the session default: %v", err)
	}
	// Reset closes the idle connections and the connections that are in use
	// when they return. The following query opens a connection with the new
	// default.
	f.env.DB.Pool.Reset()
	f.env.DB.SessionPool().Reset()
	var isolation string
	if err := f.env.DB.Pool.QueryRow(ctx, `SHOW default_transaction_isolation`).Scan(&isolation); err != nil {
		t.Fatal(err)
	}
	if isolation != "repeatable read" {
		t.Fatalf("session default isolation = %q, want %q", isolation, "repeatable read")
	}
}

// billingResumeMarker returns the pending automatic resume command ID of a
// sandbox, or an empty string.
func billingResumeMarker(t *testing.T, f *staleFixture, sandboxID string) string {
	t.Helper()
	var marker string
	if err := f.env.DB.Pool.QueryRow(context.Background(), `SELECT COALESCE(billing_resume_command_id::text, '') FROM sandboxes WHERE sandbox_id = $1`, sandboxID).Scan(&marker); err != nil {
		t.Fatalf("read the resume marker: %v", err)
	}
	return marker
}

// resumeWaitsForRowLock suspends the victim organization so its sandbox is
// paused and marked, switches the session default to REPEATABLE READ, recovers
// the organization, holds the sandbox row lock from a test transaction, starts
// the lease-period pass and waits until the resume write waits for that row
// lock. It returns the function that releases the row lock.
func resumeWaitsForRowLock(t *testing.T, f *staleFixture) (release func()) {
	t.Helper()
	ctx := t.Context()
	f.setPhase(t, f.victim, billing.PhaseSuspended)
	f.requirePendingSetupKick(t)
	enforceBilling(t, f.env)
	f.requirePendingSetupKick(t)
	waitState(t, f.victim.OwnerClient, f.victim.ID, f.victimSandbox, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	if !pausedByBilling(t, f.env, f.victimSandbox) {
		t.Fatalf("sandbox %s was not marked", f.victimSandbox)
	}
	useRepeatableReadSessionDefault(t, f)
	f.setPhase(t, f.victim, billing.PhaseAllowed)

	holder, err := f.env.DB.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var once bool
	release = func() {
		if !once {
			once = true
			_ = holder.Commit(context.Background())
		}
	}
	t.Cleanup(release)
	if _, err := holder.Exec(ctx, `SELECT 1 FROM sandboxes WHERE sandbox_id = $1 FOR UPDATE`, f.victimSandbox); err != nil {
		t.Fatal(err)
	}

	// The scheduled worker runs its pass under the lease period, so its writes
	// take the row lock inside a transaction.
	f.passDone = make(chan error, 1)
	go func() { f.passDone <- f.env.App.Enforcer.PassUnderLeaseForTest(t.Context()) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if err := f.env.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%FOR NO KEY UPDATE%'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			return release
		}
		if time.Now().After(deadline) {
			t.Fatal("the resume write did not wait for the sandbox row lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestBillingResumeSeesSuspensionCommittedDuringRowLockWait commits a
// suspension while the resume write waits for the sandbox row lock, with a
// session default of REPEATABLE READ. The write must read the committed
// phase after the wait, so it records no marker and sends no resume.
func TestBillingResumeSeesSuspensionCommittedDuringRowLockWait(t *testing.T) {
	t.Parallel()
	f := newStaleFixtureWith(t, 1)
	release := resumeWaitsForRowLock(t, f)
	f.setPhase(t, f.victim, billing.PhaseSuspended)
	release()
	f.finishPass(t)

	if got := resumeCommands(f.victimAgent, f.victimSandbox); got != 0 {
		t.Fatalf("resume commands for the re-suspended organization's sandbox = %d, want 0", got)
	}
	if marker := billingResumeMarker(t, f, f.victimSandbox); marker != "" {
		t.Fatalf("a resume marker %q was recorded after the suspension", marker)
	}
	if !pausedByBilling(t, f.env, f.victimSandbox) {
		t.Fatal("the re-suspended organization's sandbox lost its billing mark")
	}
	if s := getSandbox(t, f.victim.OwnerClient, f.victim.ID, f.victimSandbox); s.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("the re-suspended organization's sandbox is %v, want PAUSED", s.GetState())
	}
}

// TestBillingResumeProceedsAfterRowLockWaitWithAllowedPhase is the control:
// the phase stays allowed through the same wait, so the write records the
// marker and the pass sends one resume.
func TestBillingResumeProceedsAfterRowLockWaitWithAllowedPhase(t *testing.T) {
	t.Parallel()
	f := newStaleFixtureWith(t, 1)
	release := resumeWaitsForRowLock(t, f)
	release()
	f.finishPass(t)

	waitState(t, f.victim.OwnerClient, f.victim.ID, f.victimSandbox, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if got := resumeCommands(f.victimAgent, f.victimSandbox); got != 1 {
		t.Fatalf("resume commands for the recovered organization's sandbox = %d, want 1", got)
	}
}
