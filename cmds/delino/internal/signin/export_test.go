// SPDX-License-Identifier: Apache-2.0

package signin

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/delinoio/mono/cmds/internal/credstore"
)

// WaitForTokenRequests waits until every token request goroutine of c returned.
// Drain can return once a rotated credential is recoverable; tests use this to
// wait for the remaining publication cleanup before their seams are restored.
func WaitForTokenRequests(c *Client) { c.requests.Wait() }

// BeforeClientSpend runs f before a refresh of c spends its refresh token
// until the end of the test. Tests use it to hold the transition into spending
// while they cancel the caller and drain the client. Production sets no hook.
func BeforeClientSpend(t *testing.T, c *Client, f func()) {
	c.mu.Lock()
	c.beforeStartSpend = f
	c.mu.Unlock()
	t.Cleanup(func() {
		c.mu.Lock()
		c.beforeStartSpend = nil
		c.mu.Unlock()
	})
}

// WaitForBackgroundCleanup waits until every deferred obsolete-keychain
// cleanup started by a refresh has finished. Tests call it before restoring
// process-wide keychain hooks or inspecting pending files.
func WaitForBackgroundCleanup() { backgroundCleanupWG.Wait() }

// PendingKeyringCalls reports how many goroutines hold or wait for the
// per-entry keyring lock for entry. Tests use it to detect duplicate delete
// operations queued behind a stalled keychain call.
func PendingKeyringCalls(entry string) int {
	keyringLocks.Lock()
	defer keyringLocks.Unlock()
	if l := keyringLocks.entries[entry]; l != nil {
		return l.refs
	}
	return 0
}

// mockKeyringMu serializes the go-keyring mock, whose in-memory map is not
// thread-safe. Wrappers that stall a call do so before reaching this mutex, so
// the per-entry keyring behavior stays testable.
var mockKeyringMu sync.Mutex

// KeychainGet reads the mock keychain under the shared mock lock.
func KeychainGet(service, user string) (string, error) {
	mockKeyringMu.Lock()
	defer mockKeyringMu.Unlock()
	return keyring.Get(service, user)
}

// KeychainSet stores a mock keychain value under the shared mock lock.
func KeychainSet(service, user, secret string) error {
	mockKeyringMu.Lock()
	defer mockKeyringMu.Unlock()
	return keyring.Set(service, user, secret)
}

// KeychainDelete deletes a mock keychain value under the shared mock lock.
func KeychainDelete(service, user string) error {
	mockKeyringMu.Lock()
	defer mockKeyringMu.Unlock()
	return keyring.Delete(service, user)
}

// MockKeychain installs a thread-safe mock keychain for the test and restores
// the previous keychain functions afterwards.
func MockKeychain(t *testing.T) {
	t.Helper()
	keyring.MockInit()
	previousGet, previousSet, previousDelete := keyringGet, keyringSet, keyringDelete
	keyringGet, keyringSet, keyringDelete = KeychainGet, KeychainSet, KeychainDelete
	t.Cleanup(func() {
		keyringGet, keyringSet, keyringDelete = previousGet, previousSet, previousDelete
	})
}

// OnKeychainGet runs f in every read of the keychain until the end of the
// test.
func OnKeychainGet(t *testing.T, f func()) {
	previous := keyringGet
	keyringGet = func(service, user string) (string, error) { f(); return KeychainGet(service, user) }
	t.Cleanup(func() { keyringGet = previous })
}

// FailKeychainGet makes every read of the keychain return err until the end of
// the test. A nil err makes every read return an empty value.
func FailKeychainGet(t *testing.T, err error) {
	previous := keyringGet
	keyringGet = func(string, string) (string, error) { return "", err }
	t.Cleanup(func() { keyringGet = previous })
}

// OnKeychainSet runs f in every write to the keychain, before the keychain
// stores the entry, until the end of the test.
func OnKeychainSet(t *testing.T, f func(entry string)) {
	previous := keyringSet
	keyringSet = func(service, user, secret string) error { f(user); return KeychainSet(service, user, secret) }
	t.Cleanup(func() { keyringSet = previous })
}

// OnKeychainDeleted runs f after every deletion from the keychain until the
// end of the test.
func OnKeychainDeleted(t *testing.T, f func(entry string)) {
	previous := keyringDelete
	keyringDelete = func(service, user string) error {
		err := KeychainDelete(service, user)
		f(user)
		return err
	}
	t.Cleanup(func() { keyringDelete = previous })
}

// SetKeychainCancelWait changes the wait for the keychain after a
// cancellation until the end of the test.
func SetKeychainCancelWait(t *testing.T, d time.Duration) {
	previous := keychainCancelWait
	keychainCancelWait = d
	t.Cleanup(func() { keychainCancelWait = previous })
}

// SetKeychainWait changes the wait for an unanswered keychain call until the
// end of the test.
func SetKeychainWait(t *testing.T, d time.Duration) {
	previous := keychainWait
	keychainWait = d
	t.Cleanup(func() { keychainWait = previous })
}

// WrapKeychainDelete wraps every keychain deletion until the end of the test.
// next performs the deletion that the wrapper replaces.
func WrapKeychainDelete(t *testing.T, wrap func(entry string, next func() error) error) {
	previous := keyringDelete
	keyringDelete = func(service, user string) error {
		return wrap(user, func() error { return previous(service, user) })
	}
	t.Cleanup(func() { keyringDelete = previous })
}

// FailKeychainDelete makes the keychain refuse every deletion until the end of
// the test.
func FailKeychainDelete(t *testing.T, err error) {
	previous := keyringDelete
	keyringDelete = func(string, string) error { return err }
	t.Cleanup(func() { keyringDelete = previous })
}

// KeychainDeleteFailure makes every keychain deletion fail with err until the
// returned function restores the previous behavior. The test end restores it
// too.
func KeychainDeleteFailure(t *testing.T, err error) func() {
	previous := keyringDelete
	keyringDelete = func(string, string) error { return err }
	restored := false
	restore := func() {
		if !restored {
			restored = true
			keyringDelete = previous
		}
	}
	t.Cleanup(restore)
	return restore
}

// FailPendingScanAfter lets the next allowed pending-publication scans use the
// real reader and makes later scans return err until the end of the test.
func FailPendingScanAfter(t *testing.T, allowed int, err error) {
	previous := pendingPublications
	var calls atomic.Int32
	pendingPublications = func(ctx context.Context, st credstore.Store, deadline time.Time) ([]credstore.PendingPublication, error) {
		if int(calls.Add(1)) > allowed {
			return nil, err
		}
		return previous(ctx, st, deadline)
	}
	t.Cleanup(func() { pendingPublications = previous })
}

// FailPendingRemoval makes the next count pending-publication removals return
// err until the end of the test. A negative count fails every removal.
func FailPendingRemoval(t *testing.T, count int, err error) {
	previous := removePending
	remaining := count
	removePending = func(st credstore.Store, name string) error {
		if remaining != 0 {
			remaining--
			return err
		}
		return previous(st, name)
	}
	t.Cleanup(func() { removePending = previous })
}
