// SPDX-License-Identifier: Apache-2.0

package signin

import "testing"

// FailKeychainDelete makes the keychain refuse every deletion until the end of
// the test.
func FailKeychainDelete(t *testing.T, err error) {
	previous := keyringDelete
	keyringDelete = func(string, string) error { return err }
	t.Cleanup(func() { keyringDelete = previous })
}
