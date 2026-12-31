// SPDX-License-Identifier: Apache-2.0

package signin

import (
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/delinoio/mono/cmds/internal/credstore"
)

// OnKeychainGet runs f in every read of the keychain until the end of the
// test.
func OnKeychainGet(t *testing.T, f func()) {
	previous := keyringGet
	keyringGet = func(service, user string) (string, error) { f(); return keyring.Get(service, user) }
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
	keyringSet = func(service, user, secret string) error { f(user); return keyring.Set(service, user, secret) }
	t.Cleanup(func() { keyringSet = previous })
}

// OnKeychainDeleted runs f after every deletion from the keychain until the
// end of the test.
func OnKeychainDeleted(t *testing.T, f func(entry string)) {
	previous := keyringDelete
	keyringDelete = func(service, user string) error {
		err := keyring.Delete(service, user)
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

// FailKeychainDelete makes the keychain refuse every deletion until the end of
// the test.
func FailKeychainDelete(t *testing.T, err error) {
	previous := keyringDelete
	keyringDelete = func(string, string) error { return err }
	t.Cleanup(func() { keyringDelete = previous })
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
