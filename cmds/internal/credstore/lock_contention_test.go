// SPDX-License-Identifier: Apache-2.0

package credstore

import (
	"errors"
	"os"
	"sync"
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

// The refresh lock excludes another refresh and leaves the store lock free, so
// other processes can read the credentials during a token request.
func TestLockRefreshLeavesTheStoreReadable(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.WriteContent([]byte("content")); err != nil {
		t.Fatal(err)
	}
	unlock, err := s.LockRefresh(t.Context(), time.Now().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.LockRefresh(t.Context(), time.Now().Add(20*time.Millisecond)); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("second refresh lock: %v, want ErrLockTimeout", err)
	}
	if b, err := s.ReadContext(t.Context(), time.Now().Add(time.Second)); err != nil || string(b) != "content" {
		t.Fatalf("read during a refresh: %q, %v", b, err)
	}
	unlock()
	unlock, err = s.LockRefresh(t.Context(), time.Now().Add(time.Second))
	if err != nil {
		t.Fatalf("refresh lock after its release: %v", err)
	}
	unlock()
}
