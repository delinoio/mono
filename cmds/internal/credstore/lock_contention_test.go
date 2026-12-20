// SPDX-License-Identifier: Apache-2.0

package credstore

import (
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// contentionWait bounds how long a test waits for a contender to make a
// failed lock attempt. It is generous: the wait ends as soon as the attempt
// happens, so only a broken contender reaches the limit.
const contentionWait = 30 * time.Second

// lockContention observes the Store lock attempts that fail because another
// holder has the lock.
type lockContention struct {
	failed    atomic.Int64
	contended chan struct{}
	once      sync.Once
}

// observeLockContention wraps the store lock attempt until the test ends. Call
// it after the holder took the lock, so only a contender reaches the wrapper
// with a failed attempt. Tests that use it must not run in parallel, because
// the wrapper is package state. Register goroutine cleanups after this call:
// cleanups run last-in first-out, so the wrapper stays installed until every
// contender goroutine has finished.
func observeLockContention(t *testing.T) *lockContention {
	t.Helper()
	c := &lockContention{contended: make(chan struct{})}
	orig := tryLockFileFn
	tryLockFileFn = func(f *os.File) (bool, error) {
		ok, err := orig(f)
		if err == nil && !ok {
			c.failed.Add(1)
			c.once.Do(func() { close(c.contended) })
		}
		return ok, err
	}
	t.Cleanup(func() { tryLockFileFn = orig })
	return c
}

// waitContended blocks until a contender made a failed lock attempt on the
// held lock. It fails the test after contentionWait, which also covers an
// operation that returned without ever trying the lock.
func (c *lockContention) waitContended(t *testing.T, returned <-chan struct{}) {
	t.Helper()
	select {
	case <-c.contended:
	case <-returned:
		t.Fatal("the operation returned without a failed lock attempt on the held lock")
	case <-time.After(contentionWait):
		t.Fatalf("no failed lock attempt on the held lock within %v", contentionWait)
	}
}

// TestLockContentionObserverIgnoresUncontendedOperation shows that an
// operation that runs after the holder released the lock never reaches the
// contention milestone, so it cannot satisfy the contention assertion.
func TestLockContentionObserverIgnoresUncontendedOperation(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.Save(&Credentials{RefreshToken: "r"}); err != nil {
		t.Fatal(err)
	}
	unlock, err := s.lock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
	c := observeLockContention(t)
	unlock()
	if err := s.Delete(); err != nil {
		t.Fatal(err)
	}
	if n := c.failed.Load(); n != 0 {
		t.Fatalf("an operation after release counted %d failed lock attempts", n)
	}
	select {
	case <-c.contended:
		t.Fatal("an operation after release reached the contention milestone")
	default:
	}
}

// TestLockContentionObserverSeesHeldLock shows that the observer reports a
// contender that waits on a held lock, and that the contender then finishes
// after the release.
func TestLockContentionObserverSeesHeldLock(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	unlock, err := s.lock()
	if err != nil {
		t.Fatal(err)
	}
	var unlockOnce sync.Once
	release := func() { unlockOnce.Do(unlock) }
	t.Cleanup(release)
	c := observeLockContention(t)
	finished := make(chan struct{})
	t.Cleanup(func() {
		release()
		<-finished
	})
	go func() {
		defer close(finished)
		_ = s.WithLock(func() error { return nil })
	}()
	c.waitContended(t, finished)
	release()
	<-finished
}
