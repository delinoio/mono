// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// savedOrganization returns the organization ID in config.json, or "" when
// the file or the field is missing.
func savedOrganization(t *testing.T, f *fixture) string {
	t.Helper()
	s, err := (&app{env: Env{LookupEnv: func(k string) (string, bool) { v, ok := f.env[k]; return v, ok }}}).loadSettings()
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	return s.OrganizationID
}

func TestOrgUseWaitsForSettingsLock(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	other := f.srv.AddOrganization("other").GetOrganizationId()
	f.ok("", "org", "use", f.org)
	held, release := holdResponse(t, f, sandrunv1connect.OrganizationServiceGetOrganizationProcedure)
	used := start(f, "org", "use", other)
	awaitHeld(t, held, used)
	lock := holdSettingsLock(t, credstore.Store{Dir: f.cfg})
	release()
	select {
	case r := <-used:
		t.Fatalf("org use finished while the settings lock was held: %+v", r)
	case <-time.After(300 * time.Millisecond):
	}
	if got := savedOrganization(t, f); got != f.org {
		t.Fatalf("saved organization changed to %q while the lock was held", got)
	}
	if err := lock.stop(lockSetupTimeout); err != nil {
		t.Fatal(err)
	}
	if r := <-used; r.code != ExitOK {
		t.Fatalf("org use exited %d: %s", r.code, r.stderr)
	}
	if got := savedOrganization(t, f); got != other {
		t.Fatalf("saved organization = %q, want %q", got, other)
	}
}

// holdResponse delays the next response of procedure after the fake server has
// handled the request. held closes when the response is ready, and release
// delivers it. Commands started before the call keep their transport.
func holdResponse(t *testing.T, f *fixture, procedure string) (held <-chan struct{}, release func()) {
	t.Helper()
	next := http.DefaultTransport
	if f.httpClient != nil {
		next = f.httpClient.Transport
	}
	ready := make(chan struct{})
	released := make(chan struct{})
	release = sync.OnceFunc(func() { close(released) })
	t.Cleanup(release)
	var taken atomic.Bool
	f.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		res, err := next.RoundTrip(r)
		if r.URL.Path == procedure && taken.CompareAndSwap(false, true) {
			close(ready)
			select {
			case <-released:
			case <-r.Context().Done():
			}
		}
		return res, err
	})}
	return ready, release
}

// lockSetupTimeout bounds the wait of a test for a lock holder to acquire or
// release a lock.
const lockSetupTimeout = 10 * time.Second

// lockHolder runs a lock function in the background. Its callback reports that
// the lock is held and keeps it until stop or release.
type lockHolder struct {
	locked   chan struct{}
	unlock   chan struct{}
	finished chan struct{}
	release  func()
	err      error // the result of the lock function; valid after finished closes
}

// startLockHolder calls withLock in a goroutine, in the shape of
// credstore.Store.WithLock.
func startLockHolder(withLock func(func() error) error) *lockHolder {
	h := &lockHolder{
		locked:   make(chan struct{}),
		unlock:   make(chan struct{}),
		finished: make(chan struct{}),
	}
	h.release = sync.OnceFunc(func() { close(h.unlock) })
	go func() {
		defer close(h.finished)
		h.err = withLock(func() error {
			close(h.locked)
			<-h.unlock
			return nil
		})
	}()
	return h
}

// awaitLocked waits until the callback holds the lock. A lock function that
// finishes first, as it does when it cannot acquire the lock, returns its own
// error here instead of leaving the wait to the timeout.
func (h *lockHolder) awaitLocked(timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-h.locked:
		return nil
	case <-h.finished:
		if h.err == nil {
			return errors.New("the lock function returned before its callback ran")
		}
		return h.err
	case <-timer.C:
		return errors.New("the lock was not acquired in time")
	}
}

// stop releases the lock, which is safe to repeat, and returns the result of
// the lock function. It returns an error when the lock function does not
// finish within timeout.
func (h *lockHolder) stop(timeout time.Duration) error {
	h.release()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-h.finished:
		return h.err
	case <-timer.C:
		return errors.New("the lock was not released in time")
	}
}

// holdSettingsLock takes the store lock and keeps it until the returned holder is
// stopped or the test ends. The release is registered before the wait for the
// lock, so a failure at any later point still releases an acquired lock.
func holdSettingsLock(t *testing.T, st credstore.Store) *lockHolder {
	t.Helper()
	h := startLockHolder(st.WithLock)
	t.Cleanup(func() {
		if err := h.stop(lockSetupTimeout); err != nil {
			t.Errorf("release the store lock: %v", err)
		}
	})
	if err := h.awaitLocked(lockSetupTimeout); err != nil {
		t.Fatalf("take the store lock: %v", err)
	}
	return h
}

// start runs a command in the background.
func start(f *fixture, args ...string) <-chan result {
	done := make(chan result, 1)
	go func() { done <- f.run("", args...) }()
	return done
}

// awaitHeld waits until the response of a started command is held.
func awaitHeld(t *testing.T, held <-chan struct{}, done <-chan result) {
	t.Helper()
	select {
	case <-held:
	case r := <-done:
		t.Fatalf("command finished before its response was held: %+v", r)
	case <-time.After(10 * time.Second):
		t.Fatal("no response was held")
	}
}
