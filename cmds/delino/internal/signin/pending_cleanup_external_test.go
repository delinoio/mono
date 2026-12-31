// SPDX-License-Identifier: Apache-2.0

package signin_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/internal/credstore"
)

// Cleanup of an obsolete keychain entry after the publication succeeded must
// not stop a later refresh. The pending file stays for a later retry, and the
// refresh continues with the stored sign-in.
func TestRefreshIgnoresObsoleteKeychainCleanupFailure(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	keyring.MockInit()
	f := newFixture(t)
	delete(f.env, signin.EnvLoginStore)
	f.logto.SetLifetime(0)
	if s := f.login(t); s.Storage != signin.Keychain {
		t.Fatalf("storage %q, want keychain", s.Storage)
	}
	restore := signin.KeychainDeleteFailure(t, errors.New("keychain locked"))

	if token := f.token(t, signin.SandRun); token == "" {
		t.Fatal("the first refresh returned an empty token")
	}
	pending, err := (credstore.Store{Dir: f.dir}).PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) == 0 {
		t.Fatal("the failed obsolete-entry cleanup left no pending publication")
	}
	if token := f.token(t, signin.SandRun); token == "" {
		t.Fatal("the second refresh returned an empty token")
	}
	if n := f.logto.Refreshes(signin.SandRun.Resource); n != 2 {
		t.Fatalf("%d refreshes, want 2", n)
	}
	signin.WaitForBackgroundCleanup()

	restore()
	if token := f.token(t, signin.SandRun); token == "" {
		t.Fatal("the refresh after cleanup recovery returned an empty token")
	}
	signin.WaitForBackgroundCleanup()
	pending, err = (credstore.Store{Dir: f.dir}).PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("%d pending publications remain after cleanup recovery, want none", len(pending))
	}
	if n := f.logto.Refreshes(signin.SandRun.Resource); n != 3 {
		t.Fatalf("%d refreshes, want 3", n)
	}
}

// A persistent obsolete-keychain cleanup failure must not stop a login that
// stores the new sign-in in the credential file.
func TestLoginWithFileStorageContinuesAfterObsoleteKeychainCleanupFailure(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	keyring.MockInit()
	f := newFixture(t)
	delete(f.env, signin.EnvLoginStore)
	f.logto.SetLifetime(0)
	if s := f.login(t); s.Storage != signin.Keychain {
		t.Fatalf("storage %q, want keychain", s.Storage)
	}
	signin.KeychainDeleteFailure(t, errors.New("keychain locked"))

	if token := f.token(t, signin.SandRun); token == "" {
		t.Fatal("the refresh returned an empty token")
	}
	pending, err := (credstore.Store{Dir: f.dir}).PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) == 0 {
		t.Fatal("the failed obsolete-entry cleanup left no pending publication")
	}
	signin.WaitForBackgroundCleanup()

	f.env[signin.EnvLoginStore] = string(signin.File)
	if s := f.login(t); s.Storage != signin.File {
		t.Fatalf("storage %q, want file", s.Storage)
	}
	if f.file(t) == "" {
		t.Fatal("the file-backed login stored no credential file")
	}
}

// A stalled deletion of an obsolete keychain entry must not block the read of
// the active entry, so the next refresh continues with the stored credential.
func TestRefreshContinuesWhileObsoleteKeychainDeleteStalls(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	keyring.MockInit()
	signin.SetKeychainWait(t, 150*time.Millisecond)
	f := newFixture(t)
	delete(f.env, signin.EnvLoginStore)
	f.logto.SetLifetime(0)
	if s := f.login(t); s.Storage != signin.Keychain {
		t.Fatalf("storage %q, want keychain", s.Storage)
	}
	var stored map[string]any
	if err := json.Unmarshal([]byte(f.file(t)), &stored); err != nil {
		t.Fatal(err)
	}
	if _, ok := stored["refresh_id"].(string); !ok {
		t.Fatalf("stored record has no refresh_id: %v", stored)
	}
	st := credstore.Store{Dir: f.dir}
	b, err := json.Marshal(map[string]any{
		"version":                 1,
		"session_id":              stored["session_id"],
		"previous_keychain_entry": "obsolete-entry",
		"record":                  stored,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SavePending(b); err != nil {
		t.Fatal(err)
	}
	if err := keyring.Set("delino", "obsolete-entry", "refresh-old"); err != nil {
		t.Fatal(err)
	}

	block := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(block) }) }
	t.Cleanup(release)
	signin.WrapKeychainDelete(t, func(entry string, next func() error) error {
		if entry == "obsolete-entry" {
			<-block
		}
		return next()
	})

	if token := f.token(t, signin.SandRun); token == "" {
		t.Fatal("the refresh while the obsolete delete stalled returned an empty token")
	}
	if n := f.logto.Refreshes(signin.SandRun.Resource); n != 1 {
		t.Fatalf("%d refreshes while the obsolete delete stalled, want 1", n)
	}
	release()
	signin.WaitForBackgroundCleanup()
	if token := f.token(t, signin.SandRun); token == "" {
		t.Fatal("the refresh after the obsolete delete finished returned an empty token")
	}
	signin.WaitForBackgroundCleanup()
	pending, err := st.PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("%d pending publications remain after cleanup recovery, want none", len(pending))
	}
	if _, err := keyring.Get("delino", "obsolete-entry"); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("obsolete keychain entry remained: %v", err)
	}
	if n := f.logto.Refreshes(signin.SandRun.Resource); n != 2 {
		t.Fatalf("%d refreshes after recovery, want 2", n)
	}
}

// A stalled obsolete-keychain cleanup must not consume a short refresh
// deadline: the refresh still runs, and the pending record stays for retry.
func TestShortDeadlineRefreshContinuesWhileObsoleteKeychainDeleteStalls(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	keyring.MockInit()
	signin.SetKeychainWait(t, 5*time.Second)
	f := newFixture(t)
	delete(f.env, signin.EnvLoginStore)
	f.logto.SetLifetime(0)
	if s := f.login(t); s.Storage != signin.Keychain {
		t.Fatalf("storage %q, want keychain", s.Storage)
	}
	var stored map[string]any
	if err := json.Unmarshal([]byte(f.file(t)), &stored); err != nil {
		t.Fatal(err)
	}
	st := credstore.Store{Dir: f.dir}
	b, err := json.Marshal(map[string]any{
		"version":                 1,
		"session_id":              stored["session_id"],
		"previous_keychain_entry": "obsolete-entry",
		"record":                  stored,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SavePending(b); err != nil {
		t.Fatal(err)
	}
	if err := keyring.Set("delino", "obsolete-entry", "refresh-old"); err != nil {
		t.Fatal(err)
	}

	block := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(block) }) }
	t.Cleanup(release)
	signin.WrapKeychainDelete(t, func(entry string, next func() error) error {
		if entry == "obsolete-entry" {
			<-block
		}
		return next()
	})

	src, err := f.client().Source(t.Context(), signin.SandRun)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	start := time.Now()
	token, err := src.Token(ctx)
	if err != nil || token == "" {
		t.Fatalf("short-deadline refresh token = %q, error = %v", token, err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("short-deadline refresh took %s, want it to continue without waiting for obsolete cleanup", elapsed)
	}
	if n := f.logto.Refreshes(signin.SandRun.Resource); n != 1 {
		t.Fatalf("%d refreshes while obsolete delete stalled, want 1", n)
	}
	pending, err := st.PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) == 0 {
		t.Fatal("the stalled obsolete cleanup left no pending publication for retry")
	}
	if _, err := keyring.Get("delino", "obsolete-entry"); err != nil {
		t.Fatalf("obsolete entry disappeared while its delete was stalled: %v", err)
	}

	release()
	signin.WaitForBackgroundCleanup()
	pending, err = st.PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("%d pending publications remain after background cleanup, want none", len(pending))
	}
	if _, err := keyring.Get("delino", "obsolete-entry"); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("obsolete keychain entry remained after cleanup: %v", err)
	}
}
