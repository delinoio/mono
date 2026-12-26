// SPDX-License-Identifier: Apache-2.0

package signin

import (
	"errors"
	"time"

	"github.com/zalando/go-keyring"
)

// Storage names the place of the refresh token.
type Storage string

const (
	// Keychain is the keychain of the operating system: macOS Keychain,
	// Windows Credential Manager or the Linux Secret Service.
	Keychain Storage = "keychain"
	// File is the credential file, which only its owner can read.
	File Storage = "file"
)

// keychainService names the entries of this program in the keychain.
const keychainService = "delino"

// keychainWait bounds a call to the keychain, which can wait for a person to
// unlock it. A program without a display must not hang there.
var keychainWait = 20 * time.Second

var errKeychainBusy = errors.New("the OS keychain did not answer")

// Variables so that a test can change one of the calls.
var (
	keyringGet    = keyring.Get
	keyringDelete = keyring.Delete
)

func withKeychain(call func() (string, error)) (string, error) {
	type result struct {
		value string
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := call()
		done <- result{value, err}
	}()
	timer := time.NewTimer(keychainWait)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.value, r.err
	case <-timer.C:
		return "", errKeychainBusy
	}
}

func getKeychain(entry string) (string, error) {
	return withKeychain(func() (string, error) { return keyringGet(keychainService, entry) })
}

func setKeychain(entry, secret string) error {
	_, err := withKeychain(func() (string, error) { return "", keyring.Set(keychainService, entry, secret) })
	return err
}

func deleteKeychain(entry string) error {
	_, err := withKeychain(func() (string, error) { return "", keyringDelete(keychainService, entry) })
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}
