// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func pollPhaseContextErr(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// The deadline can pass before the context timer runs.
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

func pollPhase(ctx context.Context, interval time.Duration, poll func(context.Context) (bool, error)) error {
	for {
		if err := pollPhaseContextErr(ctx); err != nil {
			return err
		}
		done, pollErr := poll(ctx)
		if err := pollPhaseContextErr(ctx); err != nil {
			if pollErr != nil && !errors.Is(err, pollErr) {
				return fmt.Errorf("%w (last poll error: %w)", err, pollErr)
			}
			return err
		}
		if done || pollErr != nil {
			return pollErr
		}

		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}

func TestWaitForBillingStateRejectsLateSuccess(t *testing.T) {
	t.Parallel()
	for _, want := range []ownsandv1.SandboxState{
		ownsandv1.SandboxState_SANDBOX_STATE_PAUSED,
		ownsandv1.SandboxState_SANDBOX_STATE_RUNNING,
	} {
		t.Run(want.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				calls := 0
				err := waitForBillingState(t.Context(), want, func(ctx context.Context) (*ownsandv1.Sandbox, error) {
					calls++
					<-ctx.Done()
					return &ownsandv1.Sandbox{State: want}, nil
				})
				if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "last state "+want.String()) {
					t.Fatalf("wait for %v returned %v, want deadline with the last state", want, err)
				}
				if elapsed := time.Since(start); elapsed != time.Minute || calls != 1 {
					t.Fatalf("after %v and %d reads, want 1 minute and 1 read", elapsed, calls)
				}
			})
		})
	}
}

func TestWaitForBillingStateStopsDuringRetry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		parentEnds time.Duration
		cancel     bool
		wantErr    error
	}{
		{"phase deadline", time.Minute, false, context.DeadlineExceeded},
		{"earlier parent deadline", 50 * time.Millisecond, false, context.DeadlineExceeded},
		{"parent cancellation", 50 * time.Millisecond, true, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				parent := t.Context()
				if tc.cancel {
					ctx, cancel := context.WithCancel(parent)
					defer cancel()
					parent = ctx
					time.AfterFunc(tc.parentEnds, cancel)
				} else if tc.parentEnds < time.Minute {
					ctx, cancel := context.WithTimeout(parent, tc.parentEnds)
					defer cancel()
					parent = ctx
				}
				start := time.Now()
				calls := 0
				err := waitForBillingState(parent, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, func(ctx context.Context) (*ownsandv1.Sandbox, error) {
					calls++
					if tc.parentEnds == time.Minute {
						time.Sleep(time.Minute - 100*time.Millisecond)
					}
					return &ownsandv1.Sandbox{State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING}, nil
				})
				if !errors.Is(err, tc.wantErr) || !strings.Contains(err.Error(), "last state SANDBOX_STATE_RUNNING") {
					t.Fatalf("wait returned %v, want %v with the last state", err, tc.wantErr)
				}
				if elapsed := time.Since(start); elapsed != tc.parentEnds || calls != 1 {
					t.Fatalf("after %v and %d reads, want %v and 1 read", elapsed, calls, tc.parentEnds)
				}
			})
		})
	}
}

func TestWaitForBillingStateGivesEachTransitionItsOwnBudget(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		for _, want := range []ownsandv1.SandboxState{
			ownsandv1.SandboxState_SANDBOX_STATE_PAUSED,
			ownsandv1.SandboxState_SANDBOX_STATE_RUNNING,
		} {
			deadline := time.Now().Add(time.Minute)
			calls := 0
			err := waitForBillingState(t.Context(), want, func(ctx context.Context) (*ownsandv1.Sandbox, error) {
				calls++
				if actual, ok := ctx.Deadline(); !ok || !actual.Equal(deadline) {
					t.Fatalf("deadline = (%v, %v), want %v", actual, ok, deadline)
				}
				switch calls {
				case 1:
					return &ownsandv1.Sandbox{}, nil
				case 2:
					return nil, errors.New("temporary read failure")
				default:
					return &ownsandv1.Sandbox{State: want}, nil
				}
			})
			if err != nil || calls != 3 {
				t.Fatalf("wait for %v returned %v after %d reads, want success after 3 reads", want, err, calls)
			}
		}
	})
}

func TestWaitForExportVerificationRejectsLateSuccess(t *testing.T) {
	t.Parallel()
	for _, stallDatabase := range []bool{true, false} {
		name := "snapshot RPC"
		if stallDatabase {
			name = "database query"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				rpcCalls := 0
				err := waitForExportVerification(t.Context(), start.Add(exportVerifyWait), func(ctx context.Context) (bool, error) {
					if stallDatabase {
						<-ctx.Done()
					}
					return true, nil
				}, func(ctx context.Context) (ownsandv1.SnapshotExportState, error) {
					rpcCalls++
					if stallDatabase {
						t.Fatal("snapshot RPC started after database read exhausted the deadline")
					}
					<-ctx.Done()
					return ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED, nil
				})
				wantCalls, wantState := 1, "SNAPSHOT_EXPORT_STATE_EXPORT_FAILED"
				if stallDatabase {
					wantCalls, wantState = 0, "unobserved"
				}
				if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "matching export verified = true, tampered export state = "+wantState) {
					t.Fatalf("wait returned %v, want deadline with last export observations", err)
				}
				if elapsed := time.Since(start); elapsed != exportVerifyWait || rpcCalls != wantCalls {
					t.Fatalf("after %v and %d RPC calls, want %v and %d calls", elapsed, rpcCalls, exportVerifyWait, wantCalls)
				}
			})
		})
	}
}

func TestWaitForExportVerificationStopsDuringRetry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		initialRead    time.Duration
		cancelParentAt time.Duration
		wantElapsed    time.Duration
		wantErr        error
	}{
		{"phase deadline", exportVerifyWait - 100*time.Millisecond, 0, exportVerifyWait, context.DeadlineExceeded},
		{"parent cancellation", 0, 100 * time.Millisecond, 100 * time.Millisecond, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				parent, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.cancelParentAt > 0 {
					time.AfterFunc(tc.cancelParentAt, cancel)
				}
				start := time.Now()
				dbCalls, rpcCalls := 0, 0
				err := waitForExportVerification(parent, start.Add(exportVerifyWait), func(context.Context) (bool, error) {
					dbCalls++
					return false, nil
				}, func(context.Context) (ownsandv1.SnapshotExportState, error) {
					rpcCalls++
					time.Sleep(tc.initialRead)
					return ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED, nil
				})
				if !errors.Is(err, tc.wantErr) || !strings.Contains(err.Error(), "matching export verified = false, tampered export state = SNAPSHOT_EXPORT_STATE_EXPORTED") {
					t.Fatalf("wait returned %v, want %v with last export observations", err, tc.wantErr)
				}
				if elapsed := time.Since(start); elapsed != tc.wantElapsed || dbCalls != 1 || rpcCalls != 1 {
					t.Fatalf("after %v, %d queries and %d RPCs, want %v and one call per read", elapsed, dbCalls, rpcCalls, tc.wantElapsed)
				}
			})
		})
	}
}

func TestWaitForExportVerificationPreservesReadResults(t *testing.T) {
	t.Parallel()
	readFailure := errors.New("read failed")
	for _, tc := range []struct {
		name     string
		dbErr    error
		rpcErr   error
		wantRPCs int
		wantText string
	}{
		{name: "timely success", wantRPCs: 2},
		{"database error", readFailure, nil, 0, "read matching export verification"},
		{"RPC error", nil, readFailure, 1, "GetSnapshot"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dbCalls, rpcCalls := 0, 0
				err := waitForExportVerification(t.Context(), time.Now().Add(exportVerifyWait), func(ctx context.Context) (bool, error) {
					dbCalls++
					return dbCalls > 1, tc.dbErr
				}, func(ctx context.Context) (ownsandv1.SnapshotExportState, error) {
					rpcCalls++
					return ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED, tc.rpcErr
				})
				if tc.wantText == "" {
					if err != nil || dbCalls != 2 {
						t.Fatalf("wait returned %v after %d queries, want success after 2 queries", err, dbCalls)
					}
				} else if !errors.Is(err, readFailure) || !strings.Contains(err.Error(), tc.wantText) || dbCalls != 1 {
					t.Fatalf("wait returned %v after %d queries, want %q and the read error after 1 query", err, dbCalls, tc.wantText)
				}
				if rpcCalls != tc.wantRPCs {
					t.Fatalf("got %d RPC calls, want %d", rpcCalls, tc.wantRPCs)
				}
			})
		})
	}
}

func TestWaitForExportCleanupStopsDuringRetry(t *testing.T) {
	t.Parallel()
	const cutoff = 300 * time.Millisecond
	for _, tc := range []struct {
		name          string
		parentTimeout time.Duration
		cleanupBudget time.Duration
		cancelParent  bool
		wantErr       error
	}{
		{"cleanup deadline", 2 * time.Second, cutoff, false, context.DeadlineExceeded},
		{"earlier parent deadline", cutoff, 2 * time.Second, false, context.DeadlineExceeded},
		{"parent cancellation", 2 * time.Second, 2 * time.Second, true, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				parent, cancel := context.WithTimeout(t.Context(), tc.parentTimeout)
				defer cancel()
				if tc.cancelParent {
					time.AfterFunc(cutoff, cancel)
				}
				calls := 0
				err := waitForExportCleanup(parent, start.Add(tc.cleanupBudget), func() []string {
					calls++
					if time.Since(start) >= 400*time.Millisecond {
						return nil
					}
					return []string{"part-1", "extra"}
				})
				if !errors.Is(err, tc.wantErr) || !strings.Contains(err.Error(), "[part-1 extra]") {
					t.Fatalf("wait returned %v, want %v with the last keys", err, tc.wantErr)
				}
				if elapsed := time.Since(start); elapsed != cutoff || calls != 1 {
					t.Fatalf("after %v and %d reads, want %v and 1 read", elapsed, calls, cutoff)
				}
			})
		})
	}
}

func TestWaitForExportCleanupRejectsLateEmptyPrefix(t *testing.T) {
	t.Parallel()
	const cutoff = 300 * time.Millisecond
	for _, tc := range []struct {
		name      string
		readDelay time.Duration
	}{
		{"at the deadline", cutoff},
		{"after the deadline", cutoff + time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				err := waitForExportCleanup(t.Context(), time.Now().Add(cutoff), func() []string {
					time.Sleep(tc.readDelay)
					return nil
				})
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("wait returned %v, want deadline error", err)
				}
			})
		})
	}
}

func TestWaitForExportCleanupAcceptsTimelyEmptyPrefix(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		parent, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		calls := 0
		err := waitForExportCleanup(parent, start.Add(2*time.Second), func() []string {
			calls++
			if calls == 1 {
				return []string{"part-1"}
			}
			return nil
		})
		if elapsed := time.Since(start); err != nil || calls != 2 || elapsed != time.Second {
			t.Fatalf("after %v and %d reads, wait returned %v, want success after 1 second and 2 reads", elapsed, calls, err)
		}
	})
}

type deadlineWithoutTimer struct {
	context.Context
	deadline time.Time
}

func (c deadlineWithoutTimer) Deadline() (time.Time, bool) {
	return c.deadline, true
}

func TestPollPhaseRejectsSuccessAtTheDeadlineBeforeTheContextTimerRuns(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := deadlineWithoutTimer{t.Context(), time.Now().Add(time.Millisecond)}
		err := pollPhase(ctx, time.Second, func(ctx context.Context) (bool, error) {
			time.Sleep(time.Millisecond)
			return true, nil
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("poll returned %v, want deadline at %v", err, ctx.deadline)
		}
	})
}

func TestWaitForSandboxStateStartsNoReadAfterTheDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := deadlineWithoutTimer{t.Context(), time.Now().Add(time.Millisecond)}
		time.Sleep(time.Millisecond)
		reads := 0
		_, err := waitForSandboxState(ctx, "RUNNING", func(context.Context) (*ownsandv1.Sandbox, error) {
			reads++
			return &ownsandv1.Sandbox{State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING}, nil
		}, func(*ownsandv1.Sandbox) bool { return true })
		if !errors.Is(err, context.DeadlineExceeded) || reads != 0 {
			t.Fatalf("wait = %v after %d reads, want a deadline error without a read", err, reads)
		}
	})
}

func TestWaitForSandboxStateRejectsMatchAtTheDeadlineBeforeTheContextTimerRuns(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := deadlineWithoutTimer{t.Context(), time.Now().Add(time.Millisecond)}
		info, err := waitForSandboxState(ctx, "RUNNING", func(context.Context) (*ownsandv1.Sandbox, error) {
			time.Sleep(time.Millisecond)
			return &ownsandv1.Sandbox{State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING}, nil
		}, func(i *ownsandv1.Sandbox) bool { return i.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING })
		if !errors.Is(err, context.DeadlineExceeded) || info != nil {
			t.Fatalf("wait = %v, %v, want a deadline error", info, err)
		}
	})
}

func TestWaitForSandboxStateAcceptsTimelyMatchAndKeepsLastReadErrorOnFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		reads := 0
		running := func(i *ownsandv1.Sandbox) bool { return i.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING }
		info, err := waitForSandboxState(ctx, "RUNNING", func(context.Context) (*ownsandv1.Sandbox, error) {
			reads++
			switch reads {
			case 1:
				return nil, errors.New("transient")
			case 2:
				return &ownsandv1.Sandbox{State: ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE}, nil
			}
			return &ownsandv1.Sandbox{State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING}, nil
		}, running)
		if err != nil || !running(info) || reads != 3 {
			t.Fatalf("wait = %v, %v after %d reads, want RUNNING after 3", info, err, reads)
		}

		short, cancelShort := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancelShort()
		_, err = waitForSandboxState(short, "RUNNING", func(context.Context) (*ownsandv1.Sandbox, error) {
			return nil, errors.New("read broke")
		}, running)
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "read broke") || !strings.Contains(err.Error(), "RUNNING") {
			t.Fatalf("wait error = %v, want the deadline, the target and the last read error", err)
		}
	})
}

func TestWaitForSnapshotReady(t *testing.T) {
	t.Parallel()
	pending := &ownsandv1.Snapshot{State: ownsandv1.SnapshotState_SNAPSHOT_STATE_CREATING}
	ready := &ownsandv1.Snapshot{SnapshotId: "snap-1", State: ownsandv1.SnapshotState_SNAPSHOT_STATE_READY}
	failed := &ownsandv1.Snapshot{State: ownsandv1.SnapshotState_SNAPSHOT_STATE_FAILED}
	readFailure := errors.New("read failed")
	for _, tc := range []struct {
		name      string
		reads     []*ownsandv1.Snapshot
		readErr   error
		wantErr   error
		wantText  string
		wantReads int
	}{
		{name: "pending then ready", reads: []*ownsandv1.Snapshot{pending, ready}, wantReads: 2},
		{name: "failed", reads: []*ownsandv1.Snapshot{pending, failed}, wantText: "snapshot snap-1 failed", wantReads: 2},
		{name: "read error", reads: []*ownsandv1.Snapshot{nil}, readErr: readFailure, wantErr: readFailure, wantText: "GetSnapshot", wantReads: 1},
		{name: "never ready", reads: []*ownsandv1.Snapshot{pending}, wantErr: context.DeadlineExceeded, wantText: "snapshot snap-1 did not become ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				reads := 0
				snap, err := waitForSnapshotReady(ctx, "snap-1", func(context.Context) (*ownsandv1.Snapshot, error) {
					snap := tc.reads[min(reads, len(tc.reads)-1)]
					reads++
					return snap, tc.readErr
				})
				if tc.wantText == "" {
					if err != nil || snap != ready {
						t.Fatalf("wait = %v, %v, want the ready snapshot", snap, err)
					}
				} else if err == nil || snap != nil || !strings.Contains(err.Error(), tc.wantText) || (tc.wantErr != nil && !errors.Is(err, tc.wantErr)) {
					t.Fatalf("wait = %v, %v, want an error containing %q with cause %v", snap, err, tc.wantText, tc.wantErr)
				}
				if tc.wantReads != 0 && reads != tc.wantReads {
					t.Fatalf("got %d reads, want %d", reads, tc.wantReads)
				}
			})
		})
	}
}

func TestWaitForSnapshotReadyRejectsReadyAtOrAfterTheDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		readDelay time.Duration
	}{
		{"at the deadline", time.Second},
		{"after the deadline", time.Second + time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// The context has a deadline but no timer, so only the explicit
				// deadline check can reject the late READY read.
				ctx := deadlineWithoutTimer{t.Context(), time.Now().Add(time.Second)}
				snap, err := waitForSnapshotReady(ctx, "snap-1", func(context.Context) (*ownsandv1.Snapshot, error) {
					time.Sleep(tc.readDelay)
					return &ownsandv1.Snapshot{State: ownsandv1.SnapshotState_SNAPSHOT_STATE_READY}, nil
				})
				if !errors.Is(err, context.DeadlineExceeded) || snap != nil {
					t.Fatalf("wait = %v, %v, want a deadline error without a snapshot", snap, err)
				}
			})
		})
	}
}

func TestWaitForSnapshotReadyAcceptsReadyBeforeTheDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := deadlineWithoutTimer{t.Context(), time.Now().Add(time.Second)}
		snap, err := waitForSnapshotReady(ctx, "snap-1", func(context.Context) (*ownsandv1.Snapshot, error) {
			time.Sleep(time.Second - time.Millisecond)
			return &ownsandv1.Snapshot{State: ownsandv1.SnapshotState_SNAPSHOT_STATE_READY}, nil
		})
		if err != nil || snap == nil {
			t.Fatalf("wait = %v, %v, want a ready snapshot", snap, err)
		}
	})
}

func TestWaitForSnapshotReadyStartsNoReadAfterTheDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := deadlineWithoutTimer{t.Context(), time.Now().Add(time.Millisecond)}
		time.Sleep(time.Millisecond)
		reads := 0
		_, err := waitForSnapshotReady(ctx, "snap-1", func(context.Context) (*ownsandv1.Snapshot, error) {
			reads++
			return &ownsandv1.Snapshot{State: ownsandv1.SnapshotState_SNAPSHOT_STATE_READY}, nil
		})
		if !errors.Is(err, context.DeadlineExceeded) || reads != 0 {
			t.Fatalf("wait = %v after %d reads, want a deadline error without a read", err, reads)
		}
	})
}

func TestWaitForSnapshotReadyStopsOnCancellationDuringRetry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(100*time.Millisecond, cancel)
		start := time.Now()
		reads := 0
		_, err := waitForSnapshotReady(ctx, "snap-1", func(context.Context) (*ownsandv1.Snapshot, error) {
			reads++
			return &ownsandv1.Snapshot{State: ownsandv1.SnapshotState_SNAPSHOT_STATE_CREATING}, nil
		})
		if !errors.Is(err, context.Canceled) || reads != 1 || time.Since(start) != 100*time.Millisecond {
			t.Fatalf("wait = %v after %d reads and %v, want cancellation after 1 read and 100ms", err, reads, time.Since(start))
		}
	})
}
