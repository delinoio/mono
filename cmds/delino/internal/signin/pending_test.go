// SPDX-License-Identifier: Apache-2.0

package signin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/delinoio/mono/cmds/internal/credstore"
)

// pendingTestStore returns a credential store with an empty fake keychain.
// Tests that call it are not parallel because keyring.MockInit replaces the
// process-wide keychain.
func pendingTestStore(t *testing.T) credstore.Store {
	t.Helper()
	keyring.MockInit()
	return credstore.Store{Dir: t.TempDir()}
}

func setPendingTestEntry(t *testing.T, entry, token string) {
	t.Helper()
	if err := keyring.Set(keychainService, entry, token); err != nil {
		t.Fatalf("set keychain entry %q: %v", entry, err)
	}
}

func requirePendingTestEntry(t *testing.T, entry, want string) {
	t.Helper()
	got, err := keyring.Get(keychainService, entry)
	if err != nil {
		t.Fatalf("keychain entry %q: %v", entry, err)
	}
	if got != want {
		t.Fatalf("keychain entry %q = %q, want %q", entry, got, want)
	}
}

func requireNoPendingTestEntry(t *testing.T, entry string) {
	t.Helper()
	if _, err := keyring.Get(keychainService, entry); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("keychain entry %q still present: %v", entry, err)
	}
}

func pendingTestRecord(session, entry string) *record {
	return &record{
		Version:       recordVersion,
		SessionID:     session,
		LogtoEndpoint: "https://logto.example",
		AppID:         "delino-cli",
		Resources:     []string{SandRun.Resource},
		KeychainEntry: entry,
		AccessTokens:  map[string]accessToken{SandRun.Resource: {Token: "stale", Expiry: time.Now().Add(-time.Minute)}},
	}
}

func savePendingTestRecord(t *testing.T, st credstore.Store, rec *record) []byte {
	t.Helper()
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func readPendingTestRecord(t *testing.T, st credstore.Store) (*record, []byte) {
	t.Helper()
	b, err := st.Load(t.Context(), time.Now().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	var rec record
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	return &rec, b
}

func writePendingTestPublication(t *testing.T, st credstore.Store, pub pendingPublication) {
	t.Helper()
	b, err := json.Marshal(pub)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SavePending(b); err != nil {
		t.Fatal(err)
	}
}

func requireNoPendingTestPublications(t *testing.T, st credstore.Store) {
	t.Helper()
	pending, err := st.PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("%d pending publications remain", len(pending))
	}
}

func applyPendingTestPublication(t *testing.T, st credstore.Store) {
	t.Helper()
	if err := New(Options{}).applyPendingLocked(t.Context(), st); err != nil {
		t.Fatalf("apply pending publications: %v", err)
	}
}

// A pending publication left behind after its record reached the credential
// file must keep the active keychain entry of the stored sign-in and finish the
// cleanup of the superseded entry.
func TestPendingPublicationReplayKeepsPublishedKeychainEntry(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	st := pendingTestStore(t)
	setPendingTestEntry(t, "old-entry", "refresh-old")
	setPendingTestEntry(t, "new-entry", "refresh-new")
	active := pendingTestRecord("session-1", "new-entry")
	published := savePendingTestRecord(t, st, active)
	writePendingTestPublication(t, st, pendingPublication{
		Version:               pendingVersion,
		SessionID:             active.SessionID,
		ExpectedKeychainEntry: "old-entry",
		PreviousKeychainEntry: "old-entry",
		Record:                pendingTestRecord("session-1", "new-entry"),
	})

	applyPendingTestPublication(t, st)

	got, raw := readPendingTestRecord(t, st)
	if got.KeychainEntry != "new-entry" || got.SessionID != "session-1" {
		t.Fatalf("stored record = session %q entry %q, want session-1 new-entry", got.SessionID, got.KeychainEntry)
	}
	if !bytes.Equal(raw, published) {
		t.Fatalf("replayed publication changed the stored record: %s", raw)
	}
	requirePendingTestEntry(t, "new-entry", "refresh-new")
	requireNoPendingTestEntry(t, "old-entry")
	requireNoPendingTestPublications(t, st)
}

// A pending publication superseded by a newer stored refresh-token generation
// discards only its unreferenced keychain entries.
func TestPendingPublicationDiscardsSupersededKeychainEntries(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	st := pendingTestStore(t)
	setPendingTestEntry(t, "old-entry", "refresh-old")
	setPendingTestEntry(t, "pending-entry", "refresh-pending")
	setPendingTestEntry(t, "current-entry", "refresh-current")
	current := pendingTestRecord("session-1", "current-entry")
	currentRaw := savePendingTestRecord(t, st, current)
	writePendingTestPublication(t, st, pendingPublication{
		Version:               pendingVersion,
		SessionID:             "session-1",
		ExpectedKeychainEntry: "old-entry",
		PreviousKeychainEntry: "old-entry",
		Record:                pendingTestRecord("session-1", "pending-entry"),
	})

	applyPendingTestPublication(t, st)

	got, raw := readPendingTestRecord(t, st)
	if got.KeychainEntry != "current-entry" || !bytes.Equal(raw, currentRaw) {
		t.Fatalf("stored record changed to entry %q", got.KeychainEntry)
	}
	requirePendingTestEntry(t, "current-entry", "refresh-current")
	requireNoPendingTestEntry(t, "pending-entry")
	requireNoPendingTestEntry(t, "old-entry")
	requireNoPendingTestPublications(t, st)
}

// The stored sign-in can reference an entry that a discarded pending
// publication also names. Deletion must check the stored reference, not only
// the session or generation equality.
func TestPendingPublicationPreservesStoredEntryReferencedByPending(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	st := pendingTestStore(t)
	setPendingTestEntry(t, "active-entry", "refresh-active")
	setPendingTestEntry(t, "old-entry", "refresh-old")
	active := pendingTestRecord("session-2", "active-entry")
	activeRaw := savePendingTestRecord(t, st, active)
	writePendingTestPublication(t, st, pendingPublication{
		Version:               pendingVersion,
		SessionID:             "session-1",
		ExpectedKeychainEntry: "old-entry",
		PreviousKeychainEntry: "old-entry",
		Record:                pendingTestRecord("session-1", "active-entry"),
	})

	applyPendingTestPublication(t, st)

	got, raw := readPendingTestRecord(t, st)
	if got.KeychainEntry != "active-entry" || got.SessionID != "session-2" || !bytes.Equal(raw, activeRaw) {
		t.Fatalf("stored record changed to session %q entry %q", got.SessionID, got.KeychainEntry)
	}
	requirePendingTestEntry(t, "active-entry", "refresh-active")
	requireNoPendingTestEntry(t, "old-entry")
	requireNoPendingTestPublications(t, st)
}

// When the pending file cannot be removed after publication, the next command
// replays it. The replay must keep the entry that the stored sign-in references
// and remove the pending file.
func TestPendingPublicationCleanupFailureReplaysSafely(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring and removePending.
	st := pendingTestStore(t)
	setPendingTestEntry(t, "old-entry", "refresh-old")
	setPendingTestEntry(t, "new-entry", "refresh-new")
	savePendingTestRecord(t, st, pendingTestRecord("session-1", "old-entry"))
	writePendingTestPublication(t, st, pendingPublication{
		Version:               pendingVersion,
		SessionID:             "session-1",
		ExpectedKeychainEntry: "old-entry",
		PreviousKeychainEntry: "old-entry",
		Record:                pendingTestRecord("session-1", "new-entry"),
	})
	original := removePending
	t.Cleanup(func() { removePending = original })
	var calls atomic.Int32
	removePending = func(st credstore.Store, name string) error {
		if calls.Add(1) == 1 {
			return errors.New("pending cleanup failed")
		}
		return original(st, name)
	}

	applyPendingTestPublication(t, st)

	pending, err := st.PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("%d pending publications remain after failed cleanup, want 1", len(pending))
	}
	got, _ := readPendingTestRecord(t, st)
	if got.KeychainEntry != "new-entry" {
		t.Fatalf("stored record entry = %q, want new-entry", got.KeychainEntry)
	}
	requirePendingTestEntry(t, "new-entry", "refresh-new")
	requireNoPendingTestEntry(t, "old-entry")

	applyPendingTestPublication(t, st)

	requirePendingTestEntry(t, "new-entry", "refresh-new")
	requireNoPendingTestEntry(t, "old-entry")
	requireNoPendingTestPublications(t, st)
}

// Logout without a credential file still removes a pending publication and
// its unreferenced keychain entries.
func TestLogoutWithoutCredentialFileDiscardsPendingPublication(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	st := pendingTestStore(t)
	setPendingTestEntry(t, "old-entry", "refresh-old")
	setPendingTestEntry(t, "new-entry", "refresh-new")
	writePendingTestPublication(t, st, pendingPublication{
		Version:               pendingVersion,
		SessionID:             "session-1",
		ExpectedKeychainEntry: "old-entry",
		PreviousKeychainEntry: "old-entry",
		Record:                pendingTestRecord("session-1", "new-entry"),
	})
	c := New(Options{LookupEnv: func(k string) (string, bool) {
		if k == EnvConfigDir {
			return st.Dir, true
		}
		return "", false
	}})

	revoked, err := c.Logout(t.Context())

	if err != nil || !revoked {
		t.Fatalf("logout: revoked %v, error %v", revoked, err)
	}
	requireNoPendingTestEntry(t, "new-entry")
	requireNoPendingTestEntry(t, "old-entry")
	requireNoPendingTestPublications(t, st)
}

// Keychain cleanup of obsolete entries must stop at the caller deadline instead
// of holding the command and its drain until the keychain wait ends.
func TestPendingPublicationCleanupHonorsDeadline(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring and keychain wait.
	st := pendingTestStore(t)
	setPendingTestEntry(t, "old-entry", "refresh-old")
	setPendingTestEntry(t, "new-entry", "refresh-new")
	savePendingTestRecord(t, st, pendingTestRecord("session-1", "old-entry"))
	writePendingTestPublication(t, st, pendingPublication{
		Version:               pendingVersion,
		SessionID:             "session-1",
		ExpectedKeychainEntry: "old-entry",
		PreviousKeychainEntry: "old-entry",
		Record:                pendingTestRecord("session-1", "new-entry"),
	})
	previousWait := keychainWait
	keychainWait = 2 * time.Second
	previousDelete := keyringDelete
	blocked := make(chan struct{})
	released := make(chan struct{})
	keyringDelete = func(string, string) error {
		close(blocked)
		<-released
		return nil
	}
	t.Cleanup(func() {
		keyringDelete = previousDelete
		keychainWait = previousWait
		close(released)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	if err := New(Options{}).applyPendingLocked(ctx, st); err != nil {
		t.Fatalf("apply pending publications: %v", err)
	}
	elapsed := time.Since(start)

	if elapsed > time.Second {
		t.Fatalf("cleanup took %s, want it bounded by the 300ms deadline", elapsed)
	}
	select {
	case <-blocked:
	default:
		t.Fatal("keychain cleanup was not attempted")
	}
	requirePendingTestEntry(t, "new-entry", "refresh-new")
	requireNoPendingTestPublications(t, st)
}

// A keychain deletion failure during publication does not remove the entry
// that the published record references and does not keep the pending file.
func TestPendingPublicationKeychainDeleteFailureKeepsPublishedEntry(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	st := pendingTestStore(t)
	setPendingTestEntry(t, "old-entry", "refresh-old")
	setPendingTestEntry(t, "new-entry", "refresh-new")
	savePendingTestRecord(t, st, pendingTestRecord("session-1", "old-entry"))
	writePendingTestPublication(t, st, pendingPublication{
		Version:               pendingVersion,
		SessionID:             "session-1",
		ExpectedKeychainEntry: "old-entry",
		PreviousKeychainEntry: "old-entry",
		Record:                pendingTestRecord("session-1", "new-entry"),
	})
	FailKeychainDelete(t, errors.New("keychain locked"))

	applyPendingTestPublication(t, st)

	got, _ := readPendingTestRecord(t, st)
	if got.KeychainEntry != "new-entry" {
		t.Fatalf("stored record entry = %q, want new-entry", got.KeychainEntry)
	}
	requirePendingTestEntry(t, "new-entry", "refresh-new")
	requireNoPendingTestPublications(t, st)
}
