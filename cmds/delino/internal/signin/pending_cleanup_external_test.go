// SPDX-License-Identifier: Apache-2.0

package signin_test

import (
	"errors"
	"testing"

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

	restore()
	if token := f.token(t, signin.SandRun); token == "" {
		t.Fatal("the refresh after cleanup recovery returned an empty token")
	}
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

	f.env[signin.EnvLoginStore] = string(signin.File)
	if s := f.login(t); s.Storage != signin.File {
		t.Fatalf("storage %q, want file", s.Storage)
	}
	if f.file(t) == "" {
		t.Fatal("the file-backed login stored no credential file")
	}
}
