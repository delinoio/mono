// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux

package agent

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
)

func TestEnrollStopsBeforeCallWhenPendingKeyIsNotDurable(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root opens a directory without the read permission")
	}
	for _, tc := range []struct {
		name   string
		failed string
		reopen bool
	}{
		{name: "state directory", failed: "parent/child/state"},
		{name: "previously created ancestor", failed: "parent", reopen: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := testcp.New(t)
			cp.ConsumeEnrollToken()
			client, err := cpclient.New(cp.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			// Production resolves the state directory with filepath.EvalSymlinks
			// before it flushes, so the permission error names the physical
			// path. Resolve the fixture root the same way, once, so the
			// expected path is right when TMPDIR is a symlink.
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(root, "parent", "child", "state")
			st, err := store.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			if tc.reopen {
				// Open the existing tree with a second Store before the first
				// enrollment, while it still has no identity.
				st, err = store.Open(dir)
				if err != nil {
					t.Fatal(err)
				}
			}
			blocked := filepath.Join(root, tc.failed)
			// Write and search access allow the identity write. Flushing
			// the directory entries also requires read access.
			if err := os.Chmod(blocked, 0o300); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(blocked, 0o700) })
			enroll := func() (*store.Identity, error) {
				return Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger())
			}
			requireSyncFailure := func() {
				t.Helper()
				_, err := enroll()
				var pathErr *fs.PathError
				if !errors.As(err, &pathErr) || !errors.Is(err, fs.ErrPermission) || pathErr.Op != "open" || pathErr.Path != blocked {
					t.Errorf("Enroll error = %v, want permission failure opening %s", err, blocked)
				}
				if calls := len(cp.EnrollPublicKeys()); calls != 0 {
					t.Fatalf("%d Enroll calls reached the control plane while %s could not be flushed", calls, blocked)
				}
			}
			requireSyncFailure()
			pendingKey := requirePendingKey(t, st)
			if tc.reopen {
				// Retry from a fresh Store that sees the saved pending key.
				st, err = store.Open(dir)
				if err != nil {
					t.Fatal(err)
				}
			}
			requireSyncFailure()
			if err := os.Chmod(blocked, 0o700); err != nil {
				t.Fatal(err)
			}
			id, err := enroll()
			if err != nil {
				t.Fatalf("retry: %v", err)
			}
			if id.DeviceID == "" {
				t.Fatal("retry returned no device ID")
			}
			if keys := cp.EnrollPublicKeys(); len(keys) != 1 || !bytes.Equal(keys[0], pendingKey) {
				t.Fatal("want one Enroll call with the original pending public key")
			}
		})
	}
}

// TestEnrollKeyIsOnDiskWhenCallArrives checks that the pending key is
// stored when the Enroll call reaches the control plane, and that a retry
// after a lost response sends the same key (the token is single-use for its
// first key).
func TestEnrollKeyIsOnDiskWhenCallArrives(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	cp.ConsumeEnrollToken()
	cp.DropNextEnrollResponse()
	hold := cp.HoldNextEnroll()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	client, err := cpclient.New(cp.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	first := enrollAsync(t, context.Background(), st, client)
	if err := waitForEnrollArrival(hold, first); err != nil {
		t.Fatal(err)
	}
	onDisk := requirePendingKey(t, st)
	hold.Release()
	if r := <-first; r.err == nil {
		t.Fatal("enroll succeeded although the response was dropped")
	}
	if _, err := Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	keys := cp.EnrollPublicKeys()
	if len(keys) != 2 || string(keys[0]) != string(onDisk) || string(keys[1]) != string(onDisk) {
		t.Fatalf("Enroll calls used keys %x, want two calls with the stored key %x", keys, onDisk)
	}
}

// TestEnrollFlushesCompletionBeforeSuccess checks the order of the completion
// writes with a recorded directory flush: the flush after the origin write sees
// the new origin and still the pending key, and the flush after the completed
// identity write sees the device and organization IDs. A failed flush at
// either step is an enrollment error and Enroll returns no identity.
func TestEnrollFlushesCompletionBeforeSuccess(t *testing.T) { //nolint:paralleltest // Not parallel: replaces store.syncDir.
	errFlush := errors.New("synthetic flush failure")
	for _, tc := range []struct {
		name string
		// failAt is the 1-based completion flush that fails; 0 means none.
		failAt int
	}{
		{name: "success"},
		{name: "origin flush fails", failAt: 1},
		{name: "identity flush fails", failAt: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := testcp.New(t)
			cp.ConsumeEnrollToken()
			client, err := cpclient.New(cp.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			st, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			stateDir, err := filepath.EvalSymlinks(st.Dir())
			if err != nil {
				t.Fatal(err)
			}
			var pendingSeed []byte
			// completionFlushes holds what each flush of the state directory
			// itself saw after the Enroll call. The flushes before the call
			// (the pending key and its ancestors) are not recorded.
			type snapshot struct {
				origin   string
				identity store.Identity
			}
			var completion []snapshot
			restore := store.SetSyncDirForTest(func(path string) error {
				if len(cp.EnrollPublicKeys()) == 0 {
					return nil
				}
				if path != stateDir {
					t.Errorf("completion flushed %s, want only %s", path, stateDir)
					return nil
				}
				agentState, err := st.LoadAgent()
				if err != nil {
					t.Errorf("read agent state at flush %d: %v", len(completion)+1, err)
					return nil
				}
				id, err := st.LoadIdentity()
				if err != nil {
					t.Errorf("read identity at flush %d: %v", len(completion)+1, err)
					return nil
				}
				completion = append(completion, snapshot{origin: agentState.APIURL, identity: *id})
				if len(completion) == tc.failAt {
					return errFlush
				}
				return nil
			})
			t.Cleanup(restore)

			id, err := Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger())
			wantFlushes := 2
			if tc.failAt != 0 {
				wantFlushes = tc.failAt
			}
			if len(completion) != wantFlushes {
				t.Fatalf("%d completion flushes, want %d", len(completion), wantFlushes)
			}
			first := completion[0]
			if first.origin != cp.URL {
				t.Errorf("first flush saw origin %q, want %q", first.origin, cp.URL)
			}
			if first.identity.DeviceID != "" || len(first.identity.PrivateKeySeed) == 0 {
				t.Errorf("first flush saw identity %+v, want the pending key only", first.identity)
			}
			pendingSeed = first.identity.PrivateKeySeed
			if wantFlushes == 2 {
				second := completion[1]
				if second.identity.DeviceID == "" || second.identity.OrganizationID == "" {
					t.Errorf("second flush saw identity %+v, want device and organization IDs", second.identity)
				}
				if !bytes.Equal(second.identity.PrivateKeySeed, pendingSeed) {
					t.Error("second flush saw a different key than the pending key")
				}
			}

			if tc.failAt == 0 {
				if err != nil {
					t.Fatalf("Enroll: %v", err)
				}
				if id == nil || id.DeviceID == "" {
					t.Fatalf("Enroll returned %+v, want the completed identity", id)
				}
				return
			}
			if !errors.Is(err, errFlush) || id != nil {
				t.Fatalf("Enroll = (%v, %v), want no identity and an error that wraps the flush failure", id, err)
			}
			if tc.failAt == 2 {
				// The completed identity file is already in place, so a retry
				// reports an enrolled device instead of enrolling again.
				restore()
				if _, err := Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger()); !errors.Is(err, ErrAlreadyEnrolled) {
					t.Fatalf("retry after a failed identity flush = %v, want ErrAlreadyEnrolled", err)
				}
			}
		})
	}
}
