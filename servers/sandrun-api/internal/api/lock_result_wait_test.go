// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
)

// pendingObserver stands in for an observer that finds no waiter. It returns the failure that
// the real observer reports when its context ends, and it records that it has returned.
type pendingObserver struct {
	wait     lockWait
	returned atomic.Bool
}

func (o *pendingObserver) observe(ctx context.Context) (uint32, error) {
	defer o.returned.Store(true)
	<-ctx.Done()
	return 0, o.wait.failure(ctx.Err())
}

func completedCall(t *testing.T, name string, err error) *stagedCall[struct{}] {
	t.Helper()
	call := startStagedCall(t.Context(), name, func(context.Context) (struct{}, error) {
		return struct{}{}, err
	})
	select {
	case <-call.finished():
	case <-time.After(lockWaitTimeout):
		t.Fatalf("%s did not return", name)
	}
	return call
}

func pendingCall(t *testing.T, name string) *stagedCall[struct{}] {
	t.Helper()
	call := startStagedCall(t.Context(), name, func(ctx context.Context) (struct{}, error) {
		<-ctx.Done()
		return struct{}{}, ctx.Err()
	})
	t.Cleanup(func() {
		call.cancel()
		call.join(lockWaitTimeout)
	})
	return call
}

func TestLockObserverReportsEarlyRPCError(t *testing.T) {
	t.Parallel()
	wait := lockWait{blockerPID: 42, queryPrefix: "SELECT fixture"}
	observer := &pendingObserver{wait: wait}
	original := connect.NewError(connect.CodeInternal, errors.New("fixture failure"))
	call := completedCall(t, "RemoveMember by alice", original)

	pid, err := awaitLockOrResult(t.Context(), observer.observe, "first membership request staging", call)
	if pid != 0 || err == nil {
		t.Fatalf("awaitLockOrResult = %d, %v, want an early result error", pid, err)
	}
	if !errors.Is(err, original) {
		t.Errorf("error %v does not wrap the original Connect error", err)
	}
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeInternal {
		t.Errorf("error %v does not keep the Connect code", err)
	}
	for _, want := range []string{"first membership request staging", "RemoveMember by alice"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "observe PostgreSQL lock") {
		t.Errorf("error %q reports the observer failure instead of the RPC result", err)
	}
	if !observer.returned.Load() {
		t.Error("the observer was not joined before the wait returned")
	}
}

func TestLockObserverReportsEarlySuccessAsInvalidStaging(t *testing.T) {
	t.Parallel()
	observer := &pendingObserver{wait: lockWait{blockerPID: 42, queryPrefix: "SELECT fixture"}}
	call := completedCall(t, "AcceptInvitation by carol", nil)

	_, err := awaitLockOrResult(t.Context(), observer.observe, "invitation expiry staging", call)
	if err == nil {
		t.Fatal("awaitLockOrResult succeeded for an RPC that returned before its lock wait")
	}
	for _, want := range []string{"invitation expiry staging", "AcceptInvitation by carol", "succeeded", "staging is invalid"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if !observer.returned.Load() {
		t.Error("the observer was not joined before the wait returned")
	}
}

// TestLockObserverPendingRPCWithoutWaiterKeepsObserverFailure checks that an RPC that stays
// pending does not change the bounded observer failure when no waiter appears.
func TestLockObserverPendingRPCWithoutWaiterKeepsObserverFailure(t *testing.T) {
	t.Parallel()
	wait := lockWait{blockerPID: 42, waiterPID: 43, queryPrefix: "SELECT fixture"}
	call := pendingCall(t, "RemoveMember by alice")
	observe := func(ctx context.Context) (uint32, error) {
		ctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		pid, _, err := pollLockQuery(ctx, noMatchStep, wait)
		return pid, err
	}

	pid, err := awaitLockOrResult(t.Context(), observe, "first membership request staging", call)
	if pid != 0 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("awaitLockOrResult = %d, %v, want the observer deadline failure", pid, err)
	}
	for _, want := range []string{"held by PID 42", "waiter PID 43", wait.queryPrefix} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	select {
	case <-call.finished():
		t.Error("the pending RPC returned")
	default:
	}
}

func TestLockObserverReturnsWaiterWhileRPCsStayPending(t *testing.T) {
	t.Parallel()
	first := pendingCall(t, "first")
	second := pendingCall(t, "second")
	const want = 77
	pid, err := awaitLockOrResult(t.Context(), func(context.Context) (uint32, error) { return want, nil },
		"second membership request staging", first, second)
	if err != nil || pid != want {
		t.Fatalf("awaitLockOrResult = %d, %v, want %d", pid, err, want)
	}
}

// TestLockObserverReportsFirstWorkerExitDuringSecondStage checks the second membership stage:
// the first request returns while the wait still looks for the second request's lock waiter.
func TestLockObserverReportsFirstWorkerExitDuringSecondStage(t *testing.T) {
	t.Parallel()
	observer := &pendingObserver{wait: lockWait{blockerPID: 42, queryPrefix: "SELECT fixture", excludeWaiterPID: 43}}
	released := make(chan struct{})
	original := connect.NewError(connect.CodePermissionDenied, errors.New("first worker failure"))
	first := startStagedCall(t.Context(), "RemoveMember by first-admin", func(context.Context) (struct{}, error) {
		<-released
		return struct{}{}, original
	})
	second := pendingCall(t, "UpdateMemberRole by second-admin")

	type outcome struct {
		pid uint32
		err error
	}
	result := make(chan outcome, 1)
	go func() {
		pid, err := awaitLockOrResult(t.Context(), observer.observe, "second membership request staging", first, second)
		result <- outcome{pid, err}
	}()
	select {
	case got := <-result:
		t.Fatalf("awaitLockOrResult returned %d, %v before the first worker exited", got.pid, got.err)
	case <-time.After(50 * time.Millisecond):
	}
	close(released)

	var got outcome
	select {
	case got = <-result:
	case <-time.After(lockWaitTimeout):
		t.Fatal("awaitLockOrResult did not return after the first worker exited")
	}
	if got.pid != 0 || !errors.Is(got.err, original) {
		t.Fatalf("awaitLockOrResult = %d, %v, want an error that wraps the first worker's error", got.pid, got.err)
	}
	for _, want := range []string{"second membership request staging", "RemoveMember by first-admin"} {
		if !strings.Contains(got.err.Error(), want) {
			t.Errorf("error %q does not name %q", got.err, want)
		}
	}
	if strings.Contains(got.err.Error(), "UpdateMemberRole by second-admin") {
		t.Errorf("error %q names the RPC that is still pending", got.err)
	}
}

// TestLockObserverReportsRPCResultThatFollowsObserverFailure checks that an RPC result is
// reported in preference to an observer failure that comes with it.
func TestLockObserverReportsRPCResultThatFollowsObserverFailure(t *testing.T) {
	t.Parallel()
	original := connect.NewError(connect.CodeInternal, errors.New("fixture failure"))
	call := completedCall(t, "RemoveMember by alice", original)
	observe := func(context.Context) (uint32, error) { return 0, pgx.ErrNoRows }
	_, err := awaitLockOrResult(t.Context(), observe, "first membership request staging", call)
	if !errors.Is(err, original) || errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("awaitLockOrResult error = %v, want the RPC error and not the observer failure", err)
	}
}

// TestLockObserverTeardownReleasesHolderBeforeJoiningWorkers checks the failure order: the
// RPCs are canceled, the holder is released and only then are the workers joined. The worker
// here ignores its context and returns only after the release, like an RPC that waits on the
// holder's lock.
func TestLockObserverTeardownReleasesHolderBeforeJoiningWorkers(t *testing.T) {
	t.Parallel()
	var events []string
	released := make(chan struct{})
	worker := startStagedCall(t.Context(), "worker", func(ctx context.Context) (struct{}, error) {
		<-ctx.Done()
		<-released
		return struct{}{}, ctx.Err()
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		teardownLockStage(func() {
			events = append(events, "release")
			close(released)
		}, worker)
		events = append(events, "joined")
	}()
	select {
	case <-done:
	case <-time.After(lockWaitTimeout):
		t.Fatal("teardownLockStage did not finish: it joined the worker before it released the holder")
	}
	if got := strings.Join(events, ","); got != "release,joined" {
		t.Fatalf("teardown events = %q, want release,joined", got)
	}
	select {
	case <-worker.finished():
	default:
		t.Error("the worker was not joined")
	}
}
