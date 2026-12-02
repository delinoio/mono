// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestAwaitSupervisorReplyReturnsPID(t *testing.T) {
	t.Parallel()
	reply, err := awaitSupervisorReply(context.Background(), time.Minute, func() (supervisorReply, error) {
		return supervisorReply{PID: 42}, nil
	})
	if err != nil || reply.PID != 42 {
		t.Fatalf("reply = %+v, err = %v; want PID 42", reply, err)
	}
}

func TestAwaitSupervisorReplyReturnsDecodeError(t *testing.T) {
	t.Parallel()
	want := errors.New("pipe closed")
	if _, err := awaitSupervisorReply(context.Background(), time.Minute, func() (supervisorReply, error) {
		return supervisorReply{}, want
	}); !errors.Is(err, want) {
		t.Fatalf("err = %v; want %v", err, want)
	}
}

func TestAwaitSupervisorReplyCancelReturnsPromptly(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	defer close(release)
	started := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := awaitSupervisorReply(ctx, time.Minute, func() (supervisorReply, error) {
			close(started)
			<-release
			return supervisorReply{}, nil
		})
		done <- err
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v; want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("awaitSupervisorReply stayed blocked after the context was canceled")
	}
}

func TestAwaitSupervisorReplyTimesOut(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	defer close(release)
	_, err := awaitSupervisorReply(context.Background(), 20*time.Millisecond, func() (supervisorReply, error) {
		<-release
		return supervisorReply{}, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v; want context.DeadlineExceeded", err)
	}
}

func TestReapUnresponsiveSupervisorWaitsForGracefulExit(t *testing.T) {
	t.Parallel()
	exited := make(chan struct{})
	var killed atomic.Bool
	reapDone := make(chan struct{})
	go func() {
		reapUnresponsiveSupervisor(func() { close(exited) }, func() { killed.Store(true) }, exited, time.Minute)
		close(reapDone)
	}()
	select {
	case <-reapDone:
	case <-time.After(5 * time.Second):
		t.Fatal("reaper did not finish after the supervisor exited")
	}
	if killed.Load() {
		t.Fatal("reaper killed a supervisor that exited after its control pipe closed")
	}
}

func TestReapUnresponsiveSupervisorKillsStuckSupervisor(t *testing.T) {
	t.Parallel()
	exited := make(chan struct{})
	var closed atomic.Bool
	reapDone := make(chan struct{})
	go func() {
		reapUnresponsiveSupervisor(func() { closed.Store(true) }, func() { close(exited) }, exited, 20*time.Millisecond)
		close(reapDone)
	}()
	select {
	case <-reapDone:
	case <-time.After(5 * time.Second):
		t.Fatal("reaper did not kill the stuck supervisor")
	}
	if !closed.Load() {
		t.Fatal("reaper did not close the control pipe first")
	}
}
