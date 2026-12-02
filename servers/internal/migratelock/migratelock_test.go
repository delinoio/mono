// SPDX-License-Identifier: FSL-1.1-ALv2

package migratelock

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

type fakeLocker struct {
	unlock func(ctx context.Context, conn *sql.Conn) error
}

func (f fakeLocker) SessionLock(context.Context, *sql.Conn) error { return nil }

func (f fakeLocker) SessionUnlock(ctx context.Context, conn *sql.Conn) error {
	return f.unlock(ctx, conn)
}

func TestSessionUnlockStalledReturnsWithinDeadlineAfterParentCancel(t *testing.T) {
	t.Parallel()
	parent, cancelParent := context.WithCancel(context.Background())
	cancelParent()

	l := boundedLocker{
		SessionLocker: fakeLocker{unlock: func(ctx context.Context, _ *sql.Conn) error {
			<-ctx.Done()
			return ctx.Err()
		}},
		timeout: 50 * time.Millisecond,
	}
	done := make(chan error, 1)
	go func() { done <- l.SessionUnlock(parent, nil) }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want deadline exceeded", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("SessionUnlock did not return after the cleanup deadline")
	}
}

func TestSessionUnlockResponsiveRunsUnderFreshContextAfterParentCancel(t *testing.T) {
	t.Parallel()
	parent, cancelParent := context.WithCancel(context.Background())
	cancelParent()

	var sawErr error
	var hasDeadline bool
	l := Wrap(fakeLocker{unlock: func(ctx context.Context, _ *sql.Conn) error {
		sawErr = ctx.Err()
		_, hasDeadline = ctx.Deadline()
		return nil
	}})
	if err := l.SessionUnlock(parent, nil); err != nil {
		t.Fatalf("SessionUnlock() = %v", err)
	}
	if sawErr != nil {
		t.Fatalf("unlock context was already done: %v", sawErr)
	}
	if !hasDeadline {
		t.Fatal("unlock context has no deadline")
	}
}

func TestSessionUnlockKeepsOriginalError(t *testing.T) {
	t.Parallel()
	want := errors.New("unlock failed")
	l := Wrap(fakeLocker{unlock: func(context.Context, *sql.Conn) error { return want }})
	if err := l.SessionUnlock(context.Background(), nil); !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}
