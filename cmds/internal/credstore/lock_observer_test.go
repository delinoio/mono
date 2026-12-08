// SPDX-License-Identifier: Apache-2.0

package credstore

import (
	"sync"
	"testing"
	"time"
)

// holdLock takes the store lock and returns a release function that is safe
// to call more than once.
func holdLock(t *testing.T, s Store) (release func()) {
	t.Helper()
	unlock, err := s.lock()
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release = func() { once.Do(unlock) }
	t.Cleanup(release)
	return release
}

// contend runs a locked operation on s in a goroutine and returns a channel
// that closes when the operation finished.
func contend(t *testing.T, s Store) <-chan struct{} {
	t.Helper()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_ = s.WithLock(func() error { return nil })
	}()
	return finished
}

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func TestObserveLockContentionReportsContenderOnHeldLock(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	release := holdLock(t, s)
	contended, stop := ObserveLockContention(s.Dir)
	t.Cleanup(stop)
	finished := contend(t, s)
	t.Cleanup(func() {
		release()
		<-finished
	})

	select {
	case <-contended:
	case <-finished:
		t.Fatal("the contender finished without a failed attempt on the held lock")
	case <-time.After(contentionWait):
		t.Fatalf("no failed attempt on the held lock within %v", contentionWait)
	}
	if isClosed(finished) {
		t.Fatal("the contender finished while the holder still owned the lock")
	}
	release()
	<-finished
}

func TestObserveLockContentionIgnoresOperationAfterRelease(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	release := holdLock(t, s)
	contended, stop := ObserveLockContention(s.Dir)
	t.Cleanup(stop)
	release()
	<-contend(t, s)
	if isClosed(contended) {
		t.Fatal("an operation after the release reported contention")
	}
}

func TestObserveLockContentionIgnoresOtherDirectory(t *testing.T) {
	t.Parallel()
	held := Store{Dir: t.TempDir()}
	other := Store{Dir: t.TempDir()}
	release := holdLock(t, held)
	contended, stop := ObserveLockContention(other.Dir)
	t.Cleanup(stop)
	finished := contend(t, held)
	t.Cleanup(func() {
		release()
		<-finished
	})
	<-contend(t, other)
	if isClosed(contended) {
		t.Fatal("contention on another store reached the observer")
	}
}

func TestObserveLockContentionStopRemovesObserver(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	release := holdLock(t, s)
	contended, stop := ObserveLockContention(s.Dir)
	stop()
	finished := contend(t, s)
	t.Cleanup(func() {
		release()
		<-finished
	})
	// A contender polls every lockPollInterval, so a few attempts happen
	// before this check.
	time.Sleep(20 * lockPollInterval)
	if isClosed(contended) {
		t.Fatal("a stopped observer reported contention")
	}
	release()
	<-finished
}
