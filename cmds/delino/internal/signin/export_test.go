// SPDX-License-Identifier: Apache-2.0

package signin

import (
	"testing"

	"github.com/zalando/go-keyring"
)

// OnKeychainGet runs f in every read of the keychain until the end of the
// test.
func OnKeychainGet(t *testing.T, f func()) {
	previous := keyringGet
	keyringGet = func(service, user string) (string, error) { f(); return keyring.Get(service, user) }
	t.Cleanup(func() { keyringGet = previous })
}

// FailKeychainDelete makes the keychain refuse every deletion until the end of
// the test.
func FailKeychainDelete(t *testing.T, err error) {
	previous := keyringDelete
	keyringDelete = func(string, string) error { return err }
	t.Cleanup(func() { keyringDelete = previous })
}
