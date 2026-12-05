// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
)

// startDrain runs DrainManualTopUps in a goroutine of the current synctest
// bubble and returns the channel that receives its result.
func startDrain(s *Service, ctx context.Context) <-chan error {
	result := make(chan error, 1)
	go func() { result <- s.DrainManualTopUps(ctx) }()
	return result
}

// The drain does not return while an admitted manual top-up holds its
// registration, and it returns nil once the registration ends. The fake-time
// bubble makes the first check exact: synctest.Wait returns only when every
// goroutine of the bubble is blocked, so a drain that skipped the wait would
// have returned by then. No real-time window can let a late-scheduled goroutine
// pass.
func TestDrainManualTopUpsWaitsForAdmittedChargeWithoutDatabase(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := New(Config{})
		release, err := s.admitManualTopUp()
		if err != nil {
			t.Fatalf("admitManualTopUp: %v", err)
		}
		// Ends the registration even when an assertion below fails, so the
		// bubble can exit. The function is safe to call more than once only
		// through this guard.
		released := false
		releaseOnce := func() {
			if !released {
				released = true
				release()
			}
		}
		defer releaseOnce()

		result := startDrain(s, context.Background())
		synctest.Wait()
		select {
		case err := <-result:
			t.Fatalf("DrainManualTopUps returned %v while a charge was admitted", err)
		default:
		}

		releaseOnce()
		synctest.Wait()
		select {
		case err := <-result:
			if err != nil {
				t.Fatalf("DrainManualTopUps = %v, want nil after the charge ended", err)
			}
		default:
			t.Fatal("DrainManualTopUps did not return after the charge ended")
		}
	})
}

// Once the drain started, a new manual top-up is rejected as unavailable, and
// the rejected attempt does not extend the wait.
func TestDrainManualTopUpsRejectsAdmissionAfterStart(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := New(Config{})
		release, err := s.admitManualTopUp()
		if err != nil {
			t.Fatalf("admitManualTopUp: %v", err)
		}
		released := false
		releaseOnce := func() {
			if !released {
				released = true
				release()
			}
		}
		defer releaseOnce()

		result := startDrain(s, context.Background())
		synctest.Wait()

		late, err := s.admitManualTopUp()
		if late != nil {
			late()
			t.Fatal("admitManualTopUp returned a registration after the drain started")
		}
		if got := connect.CodeOf(err); got != connect.CodeUnavailable {
			t.Fatalf("admitManualTopUp after the drain started = %v (code %v), want code %v", err, got, connect.CodeUnavailable)
		}

		// Only the first registration is outstanding, so ending it is enough.
		releaseOnce()
		synctest.Wait()
		select {
		case err := <-result:
			if err != nil {
				t.Fatalf("DrainManualTopUps = %v, want nil", err)
			}
		default:
			t.Fatal("DrainManualTopUps did not return after the admitted charge ended")
		}
	})
}

// A drain whose context expires while a charge is still admitted returns the
// context cause instead of waiting for the charge.
func TestDrainManualTopUpsReturnsContextCauseWhenChargeOutlivesDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := New(Config{})
		release, err := s.admitManualTopUp()
		if err != nil {
			t.Fatalf("admitManualTopUp: %v", err)
		}
		defer release()

		const deadline = 20 * time.Second
		ctx, cancel := context.WithTimeout(context.Background(), deadline)
		defer cancel()
		result := startDrain(s, ctx)

		// Just before the deadline the drain still waits.
		time.Sleep(deadline - time.Nanosecond)
		synctest.Wait()
		select {
		case err := <-result:
			t.Fatalf("DrainManualTopUps returned %v before its deadline", err)
		default:
		}

		// The fake clock reaches the deadline without real waiting.
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		select {
		case err := <-result:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("DrainManualTopUps = %v, want the deadline error", err)
			}
		default:
			t.Fatal("DrainManualTopUps did not return at its deadline")
		}
	})
}
