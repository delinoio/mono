// SPDX-License-Identifier: Apache-2.0

package credstore

import (
	"os"
	"path/filepath"
	"sync"
)

// lockObservers maps the cleaned directory of a store to the observer that a
// test registered for it. It is empty in production, so a lock attempt then
// costs one extra map lookup and behaves exactly as before.
var lockObservers sync.Map // string -> *lockObserver

type lockObserver struct {
	once      sync.Once
	contended chan struct{}
}

// ObserveLockContention is a test seam. It reports the first failed attempt
// to take the lock of the store in dir because another holder owns it, by
// closing the returned channel. Tests of the CLIs use it to prove that a
// token refresh waited on a held lock before they release the lock, instead
// of releasing the lock on a timer. stop removes the observer.
//
// Only lock attempts on the store in dir are observed, so tests of other
// directories can run in parallel. Registering a second observer for the same
// directory replaces the first. Production code never calls this function and
// the lock behavior does not change while an observer is registered.
func ObserveLockContention(dir string) (contended <-chan struct{}, stop func()) {
	key := filepath.Clean(dir)
	o := &lockObserver{contended: make(chan struct{})}
	lockObservers.Store(key, o)
	return o.contended, func() { lockObservers.CompareAndDelete(key, o) }
}

// tryLockFor returns the lock attempt for the store in dir: the attempt of
// tryLockFileFn, wrapped to report a failed attempt when a test observes dir.
func tryLockFor(dir string) func(*os.File) (bool, error) {
	v, ok := lockObservers.Load(filepath.Clean(dir))
	if !ok {
		return tryLockFileFn
	}
	o := v.(*lockObserver)
	return func(f *os.File) (bool, error) {
		locked, err := tryLockFileFn(f)
		if err == nil && !locked {
			o.once.Do(func() { close(o.contended) })
		}
		return locked, err
	}
}
