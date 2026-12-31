// SPDX-License-Identifier: Apache-2.0

package signin

import (
	"context"
	"errors"
	"sync"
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

// keychainCancelWait bounds the rest of a call that stores a token after the
// caller canceled. The call gets this time to finish, because the process can
// remove a new entry only while it runs.
var keychainCancelWait = 5 * time.Second

var errKeychainBusy = errors.New("the OS keychain did not answer")

// keyringLocks serializes calls that use the same keychain entry within a
// process. A call can still be running after its waiter stopped, so a later
// call for the same entry must wait for it instead of overlapping it. Calls for
// different entries proceed independently: a stalled cleanup of an obsolete
// entry must not block reading or storing the active entry.
var keyringLocks = struct {
	sync.Mutex
	entries map[string]*keyringEntryLock
}{entries: map[string]*keyringEntryLock{}}

type keyringEntryLock struct {
	mu   sync.Mutex
	refs int
}

// lockKeyringEntry serializes calls for entry and returns its unlock function.
func lockKeyringEntry(entry string) func() {
	keyringLocks.Lock()
	l := keyringLocks.entries[entry]
	if l == nil {
		l = &keyringEntryLock{}
		keyringLocks.entries[entry] = l
	}
	l.refs++
	keyringLocks.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		keyringLocks.Lock()
		l.refs--
		if l.refs == 0 {
			delete(keyringLocks.entries, entry)
		}
		keyringLocks.Unlock()
	}
}

// Variables so that a test can change one of the calls.
var (
	keyringGet    = keyring.Get
	keyringSet    = keyring.Set
	keyringDelete = keyring.Delete
)

// withKeychain runs call and waits for it at most keychainWait, or
// keychainCancelWait after the end of ctx. It returns errKeychainBusy when it
// stops waiting, and late then runs after call finishes.
func withKeychain(ctx context.Context, entry string, call func() (string, error), late func()) (string, error) {
	type result struct {
		value string
		err   error
	}
	done, abandoned := make(chan result), make(chan struct{})
	go func() {
		unlock := lockKeyringEntry(entry)
		defer unlock()
		value, err := call()
		select {
		case done <- result{value, err}:
		case <-abandoned:
			late()
		}
	}()
	timer := time.NewTimer(keychainWait)
	defer timer.Stop()
	ended := ctx.Done()
	for {
		select {
		case r := <-done:
			return r.value, r.err
		case <-ended:
			ended = nil
			timer.Reset(keychainCancelWait)
		case <-timer.C:
			close(abandoned)
			return "", errKeychainBusy
		}
	}
}

func getKeychain(entry string) (string, error) {
	return withKeychain(context.Background(), entry, func() (string, error) { return keyringGet(keychainService, entry) }, func() {})
}

// setKeychain stores secret in a new entry. When it returns errKeychainBusy,
// nothing refers to the entry, so a call that still stores it later also
// deletes it.
func setKeychain(ctx context.Context, entry, secret string) error {
	_, err := withKeychain(ctx, entry,
		func() (string, error) { return "", keyringSet(keychainService, entry, secret) },
		func() { _ = keyringDelete(keychainService, entry) })
	return err
}

func deleteKeychain(entry string) error {
	return deleteKeychainUntil(context.Background(), time.Time{}, entry)
}

// keyringDeleteOp is one in-flight delete of a keychain entry. Replays and
// logout share it, so an entry whose delete is stalled keeps one outstanding
// call instead of a growing queue of waiters.
type keyringDeleteOp struct {
	done chan struct{}
	err  error
}

var keyringDeletes = struct {
	sync.Mutex
	ops map[string]*keyringDeleteOp
}{ops: map[string]*keyringDeleteOp{}}

func startKeyringDelete(entry string, deleteFn func(string, string) error) *keyringDeleteOp {
	keyringDeletes.Lock()
	if op := keyringDeletes.ops[entry]; op != nil {
		keyringDeletes.Unlock()
		return op
	}
	op := &keyringDeleteOp{done: make(chan struct{})}
	keyringDeletes.ops[entry] = op
	keyringDeletes.Unlock()
	go func() {
		unlock := lockKeyringEntry(entry)
		defer unlock()
		err := deleteFn(keychainService, entry)
		keyringDeletes.Lock()
		if keyringDeletes.ops[entry] == op {
			delete(keyringDeletes.ops, entry)
		}
		keyringDeletes.Unlock()
		op.err = err
		close(op.done)
	}()
	return op
}

// deleteKeychainUntil removes entry and stops waiting at the end of ctx, the
// absolute deadline, or keychainWait, whichever comes first. It does not wait
// after ctx ends for a keychain that does not answer. A call that finishes
// later still deletes the entry.
func deleteKeychainUntil(ctx context.Context, deadline time.Time, entry string) error {
	return deleteKeychainUntilWith(ctx, deadline, entry, keyringDelete, keychainWait)
}

// deleteKeychainUntilWith is deleteKeychainUntil with the delete call and wait
// bound captured by the caller, so deferred cleanup does not race edits of the
// test hooks.
func deleteKeychainUntilWith(ctx context.Context, deadline time.Time, entry string, deleteFn func(string, string) error, wait time.Duration) error {
	if err := keychainDeadlineError(ctx, deadline); err != nil {
		return err
	}
	op := startKeyringDelete(entry, deleteFn)
	limit := time.NewTimer(wait)
	defer limit.Stop()
	if d, ok := ctx.Deadline(); ok && (deadline.IsZero() || d.Before(deadline)) {
		deadline = d
	}
	var byDeadline <-chan time.Time
	if !deadline.IsZero() {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return keychainDeadlineError(ctx, deadline)
		}
		timer := time.NewTimer(remaining)
		defer timer.Stop()
		byDeadline = timer.C
	}
	select {
	case <-op.done:
		if errors.Is(op.err, keyring.ErrNotFound) {
			return nil
		}
		return op.err
	case <-ctx.Done():
		return ctx.Err()
	case <-byDeadline:
		if err := keychainDeadlineError(ctx, deadline); err != nil {
			return err
		}
		return errKeychainBusy
	case <-limit.C:
		return errKeychainBusy
	}
}

// keychainDeadlineError reports a finished caller context or an absolute
// deadline that passed before ctx.Err reports it. A non-caller deadline that
// elapsed reports a busy keychain.
func keychainDeadlineError(ctx context.Context, deadline time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d, ok := ctx.Deadline(); ok && !time.Now().Before(d) {
		return context.DeadlineExceeded
	}
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return errKeychainBusy
	}
	return nil
}
