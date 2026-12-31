// SPDX-License-Identifier: Apache-2.0

package signin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/internal/atomicfile"
)

// pendingTestStore returns a credential store with an empty fake keychain.
// Tests that call it are not parallel because keyring.MockInit replaces the
// process-wide keychain.
func pendingTestStore(t *testing.T) credstore.Store {
	t.Helper()
	MockKeychain(t)
	return credstore.Store{Dir: t.TempDir()}
}

func setPendingTestEntry(t *testing.T, entry, token string) {
	t.Helper()
	if err := KeychainSet(keychainService, entry, token); err != nil {
		t.Fatalf("set keychain entry %q: %v", entry, err)
	}
}

func requirePendingTestEntry(t *testing.T, entry, want string) {
	t.Helper()
	got, err := KeychainGet(keychainService, entry)
	if err != nil {
		t.Fatalf("keychain entry %q: %v", entry, err)
	}
	if got != want {
		t.Fatalf("keychain entry %q = %q, want %q", entry, got, want)
	}
}

func requireNoPendingTestEntry(t *testing.T, entry string) {
	t.Helper()
	if _, err := KeychainGet(keychainService, entry); !errors.Is(err, keyring.ErrNotFound) {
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
	requirePendingTestPublicationCount(t, st, 0)
}

func requirePendingTestPublicationCount(t *testing.T, st credstore.Store, want int) {
	t.Helper()
	pending, err := st.PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != want {
		t.Fatalf("%d pending publications remain, want %d", len(pending), want)
	}
}

func applyPendingTestPublication(t *testing.T, st credstore.Store) {
	t.Helper()
	if err := New(Options{}).applyPendingLocked(t.Context(), st); err != nil {
		t.Fatalf("apply pending publications: %v", err)
	}
}

func pendingTestClient(st credstore.Store) *Client {
	return New(Options{LookupEnv: func(k string) (string, bool) {
		if k == EnvConfigDir {
			return st.Dir, true
		}
		return "", false
	}})
}

// A pending publication left behind after its record reached the credential
// file must keep the active keychain entry of the stored sign-in and finish the
// cleanup of the superseded entry.
func TestPendingPublicationReplayKeepsPublishedKeychainEntry(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	st := pendingTestStore(t)
	setPendingTestEntry(t, "old-entry", "refresh-old")
	setPendingTestEntry(t, "new-entry", "refresh-new")
	active := pendingTestRecord("session-1", "new-entry")
	active.RefreshID = "refresh-new"
	published := savePendingTestRecord(t, st, active)
	record := pendingTestRecord("session-1", "new-entry")
	record.RefreshID = active.RefreshID
	writePendingTestPublication(t, st, pendingPublication{
		Version:               pendingVersion,
		SessionID:             active.SessionID,
		ExpectedKeychainEntry: "old-entry",
		ExpectedRefreshID:     "refresh-old",
		PreviousKeychainEntry: "old-entry",
		Record:                record,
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

	if err := New(Options{}).applyPendingLocked(t.Context(), st); err == nil {
		t.Fatal("first apply reported no cleanup failure")
	}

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
	releaseOnce := sync.OnceFunc(func() { close(released) })
	keyringDelete = func(string, string) error {
		close(blocked)
		<-released
		return nil
	}
	t.Cleanup(func() {
		keyringDelete = previousDelete
		keychainWait = previousWait
		releaseOnce()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := New(Options{}).applyPendingLocked(ctx, st)
	elapsed := time.Since(start)

	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("apply pending publications = %v, want the caller deadline", err)
	}
	if elapsed > time.Second {
		t.Fatalf("cleanup took %s, want it bounded by the 300ms deadline", elapsed)
	}
	select {
	case <-blocked:
	default:
		t.Fatal("keychain cleanup was not attempted")
	}
	requirePendingTestEntry(t, "new-entry", "refresh-new")
	requirePendingTestEntry(t, "old-entry", "refresh-old")
	requirePendingTestPublicationCount(t, st, 1)

	releaseOnce()
	keyringDelete = previousDelete
	keychainWait = previousWait
	applyPendingTestPublication(t, st)
	requirePendingTestEntry(t, "new-entry", "refresh-new")
	requireNoPendingTestEntry(t, "old-entry")
	requireNoPendingTestPublications(t, st)
}

// A keychain deletion failure during publication keeps the active entry and
// the pending file so a later command retries the obsolete entry deletion.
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
	previousDelete := keyringDelete
	deleteErr := errors.New("keychain locked")
	FailKeychainDelete(t, deleteErr)

	if err := New(Options{}).applyPendingLocked(t.Context(), st); !errors.Is(err, deleteErr) {
		t.Fatalf("first apply error = %v, want the keychain deletion failure", err)
	}

	got, _ := readPendingTestRecord(t, st)
	if got.KeychainEntry != "new-entry" {
		t.Fatalf("stored record entry = %q, want new-entry", got.KeychainEntry)
	}
	requirePendingTestEntry(t, "new-entry", "refresh-new")
	requirePendingTestEntry(t, "old-entry", "refresh-old")
	requirePendingTestPublicationCount(t, st, 1)

	keyringDelete = previousDelete
	applyPendingTestPublication(t, st)
	requirePendingTestEntry(t, "new-entry", "refresh-new")
	requireNoPendingTestEntry(t, "old-entry")
	requireNoPendingTestPublications(t, st)
}

// A refresh that keeps the same refresh token still stores its new access
// token because the publication has a new RefreshID.
func TestPendingPublicationSameRefreshTokenUpdatesAccessToken(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	st := pendingTestStore(t)
	cur := pendingTestRecord("session-1", "")
	cur.KeychainEntry = ""
	cur.RefreshToken = "refresh-same"
	cur.RefreshID = "refresh-old"
	cur.AccessTokens = map[string]accessToken{
		SandRun.Resource: {Token: "old-access", Expiry: time.Now().Add(time.Hour)},
	}
	savePendingTestRecord(t, st, cur)
	next := pendingTestRecord("session-1", "")
	next.KeychainEntry = ""
	next.RefreshToken = "refresh-same"
	next.RefreshID = "refresh-new"
	next.AccessTokens = map[string]accessToken{
		SandRun.Resource: {Token: "new-access", Expiry: time.Now().Add(time.Hour)},
	}
	writePendingTestPublication(t, st, pendingPublication{
		Version:              pendingVersion,
		SessionID:            "session-1",
		ExpectedRefreshToken: "refresh-same",
		ExpectedRefreshID:    "refresh-old",
		Record:               next,
	})

	applyPendingTestPublication(t, st)

	got, _ := readPendingTestRecord(t, st)
	if got.RefreshID != "refresh-new" || got.AccessTokens[SandRun.Resource].Token != "new-access" {
		t.Fatalf("stored record = id %q token %q, want refresh-new and new-access", got.RefreshID, got.AccessTokens[SandRun.Resource].Token)
	}
	if got.RefreshToken != "refresh-same" {
		t.Fatalf("stored refresh token = %q, want refresh-same", got.RefreshToken)
	}
	requireNoPendingTestPublications(t, st)
}

// Logout without a credential file must report a pending cleanup failure and
// keep the pending file so a later logout retries the cleanup.
func TestLogoutWithoutCredentialFileReportsPendingRemovalFailure(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring and removePending.
	st := pendingTestStore(t)
	rec := pendingTestRecord("session-1", "")
	rec.KeychainEntry = ""
	rec.RefreshToken = "refresh-new"
	writePendingTestPublication(t, st, pendingPublication{
		Version:   pendingVersion,
		SessionID: "session-1",
		Record:    rec,
	})
	FailPendingRemoval(t, 1, errors.New("remove pending failed"))
	c := pendingTestClient(st)

	revoked, err := c.Logout(t.Context())
	var incomplete *IncompleteLogoutError
	if revoked || !errors.As(err, &incomplete) || !strings.Contains(err.Error(), "pending credential publication") {
		t.Fatalf("logout: revoked %v, error %v, want an incomplete cleanup error", revoked, err)
	}
	pending, err := st.PendingPublications()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || !bytes.Contains(pending[0].Content, []byte("refresh-new")) {
		t.Fatalf("%d pending publications remain, want the rotated credential for retry", len(pending))
	}

	revoked, err = c.Logout(t.Context())
	if err != nil || !revoked {
		t.Fatalf("later logout: revoked %v, error %v", revoked, err)
	}
	requireNoPendingTestPublications(t, st)
}

// A stalled credential sync during pending recovery must end logout at its
// deadline, release both locks, keep the pending state and not publish the
// abandoned stage later.
func TestLogoutEndsAStalledCredentialStage(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the atomicfile sync hook.
	st := pendingTestStore(t)
	old := pendingTestRecord("session-1", "")
	old.RefreshToken = "refresh-old"
	old.RefreshID = "old-id"
	oldBytes := savePendingTestRecord(t, st, old)
	rec := pendingTestRecord("session-1", "")
	rec.RefreshToken = "refresh-new"
	rec.RefreshID = "new-id"
	writePendingTestPublication(t, st, pendingPublication{
		Version:              pendingVersion,
		SessionID:            rec.SessionID,
		ExpectedRefreshToken: old.RefreshToken,
		ExpectedRefreshID:    old.RefreshID,
		Record:               rec,
	})
	c := pendingTestClient(st)
	requirePendingTestPublicationCount(t, st, 1)
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	var releaseOnce sync.Once
	releaseSync := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseSync)
	restore := atomicfile.SetSyncFileForTest(func(f *os.File) error {
		close(started)
		<-release
		err := f.Sync()
		close(finished)
		return err
	})
	t.Cleanup(restore)

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	type logoutResult struct {
		revoked bool
		err     error
	}
	done := make(chan logoutResult, 1)
	start := time.Now()
	go func() {
		revoked, err := c.Logout(ctx)
		done <- logoutResult{revoked: revoked, err: err}
	}()
	select {
	case <-started:
	case r := <-done:
		entries, _ := os.ReadDir(st.Dir)
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("logout returned before its credential sync started: revoked %v, error %v, entries %v", r.revoked, r.err, names)
	case <-time.After(2 * time.Second):
		t.Fatal("logout credential sync did not start")
	}
	select {
	case r := <-done:
		var incomplete *IncompleteLogoutError
		if r.revoked || !errors.As(r.err, &incomplete) || !errors.Is(r.err, context.DeadlineExceeded) {
			t.Fatalf("logout: revoked %v, error %v, want an incomplete timeout error", r.revoked, r.err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("logout took %s, want it to end near the deadline", elapsed)
		}
	case <-time.After(time.Second):
		releaseSync()
		t.Fatal("logout kept waiting for a stalled credential sync")
	}
	if got, err := os.ReadFile(st.Path()); err != nil || !bytes.Equal(got, oldBytes) {
		t.Fatalf("credential file after stalled logout = %q, error %v, want unchanged old record", got, err)
	}
	requirePendingTestPublicationCount(t, st, 1)
	unlock, err := st.LockRefresh(t.Context(), time.Now().Add(time.Second))
	if err != nil {
		t.Fatalf("refresh lock stayed held after a stalled logout: %v", err)
	}
	unlock()
	releaseSync()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("released logout credential sync did not finish")
	}
	restore()
	stop := time.Now().Add(2 * time.Second)
	for {
		entries, readErr := os.ReadDir(st.Dir)
		if readErr != nil {
			t.Fatal(readErr)
		}
		staged := false
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "."+credstore.FileName+".tmp-") {
				staged = true
				break
			}
		}
		if !staged {
			break
		}
		if time.Now().After(stop) {
			t.Fatal("temporary credential file remained after abandoned stage cleanup")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got, err := os.ReadFile(st.Path()); err != nil || !bytes.Equal(got, oldBytes) {
		t.Fatalf("abandoned stage changed credential = %q, error %v, want unchanged old record", got, err)
	}
	requirePendingTestPublicationCount(t, st, 1)
}

// A save deadline can expire after the rename committed but before the
// replacement worker reports success. The new credential file references the
// new keychain entry, so save must keep that entry and treat the stored
// generation as published; a later save still replaces it cleanly.
func TestLoginSaveReconcilesCommittedRenameAfterDeadline(t *testing.T) { //nolint:paralleltest // Not parallel: replaces atomicfile hooks and process-wide keyring.
	st := pendingTestStore(t)
	c := pendingTestClient(st)

	renameCommitted := make(chan struct{})
	releaseHook := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseHook) }) }
	t.Cleanup(release)
	hookDone := make(chan struct{})
	var calls atomic.Int32
	restore := atomicfile.SetReplaceContextForTest(func(_ context.Context, src, dst string, _ time.Duration) error {
		if calls.Add(1) == 1 {
			err := os.Rename(src, dst)
			if err == nil {
				close(renameCommitted)
				<-releaseHook
			}
			close(hookDone)
			return err
		}
		return os.Rename(src, dst)
	})
	t.Cleanup(restore)

	r := pendingTestRecord("session-save", "")
	// The hook blocks after the rename, so the deadline expires while the
	// committed file is already in place. Keep enough time for Windows staging
	// and sync before that deadline.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	saveDone := make(chan error, 1)
	go func() { saveDone <- c.save(ctx, st, r, "refresh-save", Keychain) }()
	select {
	case <-renameCommitted:
	case err := <-saveDone:
		t.Fatalf("save ended before the replacement committed: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("save did not commit the replacement")
	}
	select {
	case err := <-saveDone:
		if err != nil {
			t.Fatalf("first save error = %v, want reconciled success", err)
		}
	case <-time.After(5 * time.Second):
		release()
		t.Fatal("save kept waiting for a replacement that had already committed")
	}
	stored, _ := readPendingTestRecord(t, st)
	if !samePublicationRecord(stored, r) {
		t.Fatalf("stored record = %+v, want published generation %+v", stored, r)
	}
	requirePendingTestEntry(t, r.KeychainEntry, "refresh-save")
	release()
	select {
	case <-hookDone:
	case <-time.After(2 * time.Second):
		t.Fatal("replacement hook did not finish")
	}

	firstEntry := r.KeychainEntry
	r2 := pendingTestRecord("session-save", firstEntry)
	if err := c.save(t.Context(), st, r2, "refresh-save-2", Keychain); err != nil {
		t.Fatalf("retry save: %v", err)
	}
	stored, _ = readPendingTestRecord(t, st)
	if !samePublicationRecord(stored, r2) {
		t.Fatalf("stored record after retry = %+v, want %+v", stored, r2)
	}
	requirePendingTestEntry(t, r2.KeychainEntry, "refresh-save-2")
	requireNoPendingTestEntry(t, firstEntry)
}

// Logout keeps a pending publication until its keychain deletions succeed, so
// the entry names remain available for a later retry.
// Logout without a credential file or pending publication still removes an
// orphaned credential stage left by an interrupted first save.
func TestLogoutRemovesOrphanedCredentialStage(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the atomicfile sync hook.
	st := pendingTestStore(t)
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	var releaseOnce sync.Once
	releaseSync := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseSync)
	restore := atomicfile.SetSyncFileForTest(func(f *os.File) error {
		close(started)
		<-release
		err := f.Sync()
		close(finished)
		return err
	})
	t.Cleanup(restore)

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	updateDone := make(chan error, 1)
	go func() {
		updateDone <- st.Update(ctx, time.Now().Add(2*time.Second), func([]byte, bool) ([]byte, bool, error) {
			return []byte(`{"version":1}`), true, nil
		})
	}()
	select {
	case <-started:
	case err := <-updateDone:
		t.Fatalf("first save ended before its credential sync started: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("first save credential sync did not start")
	}
	select {
	case err := <-updateDone:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("first save error = %v, want context deadline exceeded", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first save did not end at its deadline")
	}
	entries, err := os.ReadDir(st.Dir)
	if err != nil {
		t.Fatal(err)
	}
	staged := false
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "."+credstore.FileName+".tmp-") {
			staged = true
			break
		}
	}
	if !staged {
		t.Fatal("interrupted first save left no credential stage")
	}

	c := pendingTestClient(st)
	revoked, err := c.Logout(t.Context())
	if err != nil || !revoked {
		releaseSync()
		t.Fatalf("logout: revoked %v, error %v, want success", revoked, err)
	}
	entries, err = os.ReadDir(st.Dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "."+credstore.FileName+".tmp-") {
			releaseSync()
			t.Fatalf("logout left orphaned credential stage %q", entry.Name())
		}
	}
	releaseSync()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("released first save sync did not finish")
	}
}

// Logout pending recovery must end at the caller deadline when the final
// replacement stalls, release both locks, and keep the pending publication.
func TestLogoutEndsAStalledCredentialReplacement(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the atomicfile replacement hook.
	st := pendingTestStore(t)
	setPendingTestEntry(t, "old-entry", "refresh-old")
	setPendingTestEntry(t, "new-entry", "refresh-new")
	old := pendingTestRecord("session-1", "old-entry")
	old.RefreshID = "refresh-old"
	savePendingTestRecord(t, st, old)
	writePendingTestPublication(t, st, pendingPublication{
		Version:               pendingVersion,
		SessionID:             "session-1",
		ExpectedKeychainEntry: "old-entry",
		ExpectedRefreshID:     "refresh-old",
		PreviousKeychainEntry: "old-entry",
		Record:                pendingTestRecord("session-1", "new-entry"),
	})
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseFn)
	staleDone := make(chan error, 1)
	var calls atomic.Int32
	restore := atomicfile.SetReplaceContextForTest(func(ctx context.Context, src, dst string, timeout time.Duration) error {
		if calls.Add(1) == 1 {
			close(started)
			<-release
			err := os.Rename(src, dst)
			staleDone <- err
			return err
		}
		return os.Rename(src, dst)
	})
	t.Cleanup(restore)

	c := pendingTestClient(st)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	type logoutResult struct {
		revoked bool
		err     error
	}
	done := make(chan logoutResult, 1)
	start := time.Now()
	go func() {
		revoked, err := c.Logout(ctx)
		done <- logoutResult{revoked: revoked, err: err}
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("stalled logout credential replacement did not start")
	}
	select {
	case r := <-done:
		var incomplete *IncompleteLogoutError
		if r.revoked || !errors.As(r.err, &incomplete) || !errors.Is(r.err, context.DeadlineExceeded) {
			t.Fatalf("logout: revoked %v, error %v, want incomplete deadline error", r.revoked, r.err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("logout took %s, want it to end near the deadline", elapsed)
		}
	case <-time.After(time.Second):
		releaseFn()
		t.Fatal("logout kept waiting for the stalled credential replacement")
	}
	unlock, err := st.LockRefresh(t.Context(), time.Now().Add(time.Second))
	if err != nil {
		t.Fatalf("refresh lock stayed held after a stalled logout replacement: %v", err)
	}
	unlock()
	locked := make(chan error, 1)
	go func() { locked <- st.WithLock(func() error { return nil }) }()
	select {
	case err := <-locked:
		if err != nil {
			t.Fatalf("store lock after a stalled logout replacement: %v", err)
		}
	case <-time.After(time.Second):
		releaseFn()
		t.Fatal("store lock stayed held after a stalled logout replacement")
	}
	got, _ := readPendingTestRecord(t, st)
	if got.KeychainEntry != "old-entry" || got.SessionID != old.SessionID || got.RefreshID != old.RefreshID {
		t.Fatalf("credential file after stalled logout replacement = entry %q, want unchanged old record", got.KeychainEntry)
	}
	requirePendingTestPublicationCount(t, st, 1)

	releaseFn()
	select {
	case err := <-staleDone:
		if err == nil {
			t.Fatal("stalled logout replacement committed stale content after its deadline")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stalled logout replacement did not finish after release")
	}
	applyPendingTestPublication(t, st)
	requirePendingTestPublicationCount(t, st, 0)
	requireNoPendingTestEntry(t, "old-entry")
	requirePendingTestEntry(t, "new-entry", "refresh-new")
}

func TestLogoutRetainsPendingUntilKeychainCleanupSucceeds(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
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
	previousDelete := keyringDelete
	FailKeychainDelete(t, errors.New("keychain locked"))
	c := pendingTestClient(st)

	revoked, err := c.Logout(t.Context())
	var incomplete *IncompleteLogoutError
	if revoked || !errors.As(err, &incomplete) {
		t.Fatalf("logout: revoked %v, error %v, want an incomplete cleanup error", revoked, err)
	}
	requirePendingTestPublicationCount(t, st, 1)
	requirePendingTestEntry(t, "new-entry", "refresh-new")
	requirePendingTestEntry(t, "old-entry", "refresh-old")

	keyringDelete = previousDelete
	revoked, err = c.Logout(t.Context())
	if err != nil || !revoked {
		t.Fatalf("later logout: revoked %v, error %v", revoked, err)
	}
	requireNoPendingTestEntry(t, "new-entry")
	requireNoPendingTestEntry(t, "old-entry")
	requireNoPendingTestPublications(t, st)
}
