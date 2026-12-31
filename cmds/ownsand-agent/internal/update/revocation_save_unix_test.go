// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package update

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestRevocationSaveFailureKeepsCreateGate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		startRevoked    bool
		manifestRevoked bool
		target          string
		wantTarget      string
	}{
		{"save first revocation", false, true, "1.1.0", "1.1.0"},
		{"change recovery target", true, true, "1.2.0", "1.1.0"},
		{"clear revocation", true, false, "1.2.0", "1.1.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			revoking := newRelease(t, nil)
			clearing := newRelease(t, func(m *Manifest, _ *[]byte) {
				m.Sequence = 2
				m.RevokedVersions = nil
			})
			u, _, _ := newUpdater(t, revoking, "0.9.0", &atomic.Bool{}, revoking.pub, clearing.pub)
			if tc.startRevoked {
				if err := update(u, "1.1.0", true); err != nil {
					t.Fatal(err)
				}
			}
			incoming := revoking
			if !tc.manifestRevoked {
				incoming = clearing
				u.opts.ManifestURL = clearing.srv.URL + "/manifest.json"
				u.opts.Keys = []ed25519.PublicKey{clearing.pub}
			}

			// Accept the exact incoming manifest before the store becomes
			// read-only. acceptManifest then returns errManifestAlreadyAccepted
			// without writing, so only the running-version revocation write can
			// hit the permission error. Without the seed, the checkpoint write
			// fails first and the test would pass without reaching that save.
			digest := sha256.Sum256(incoming.manifest)
			incomingManifest, err := Verify(incoming.manifest, incoming.sig, []ed25519.PublicKey{incoming.pub})
			if err != nil {
				t.Fatal(err)
			}
			checkpoint := store.ManifestCheckpoint{Sequence: incomingManifest.Sequence, SHA256: hex.EncodeToString(digest[:])}
			if _, err := u.opts.Store.UpdateAgent(func(st *store.AgentState) error {
				st.ReleaseManifest = &checkpoint
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			// Reads still work, but the store cannot create its temporary file.
			dir := u.opts.Store.Dir()
			if err := os.Chmod(dir, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Chmod(dir, 0o700); err != nil {
					t.Error(err)
				}
			})
			if f, err := os.CreateTemp(dir, ".permission-probe-*"); err == nil {
				f.Close()
				os.Remove(f.Name())
				t.Skip("test process can write to a read-only directory")
			} else if !errors.Is(err, fs.ErrPermission) {
				t.Fatal(err)
			}

			err = update(u, tc.target, tc.manifestRevoked)
			if !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("update did not return the store error: %v", err)
			}
			if !strings.Contains(err.Error(), "running-version revocation") {
				t.Fatalf("store error did not come from the running-version revocation save: %v", err)
			}
			requireRevokedCreate(t, u)
			requireUpdateState(t, u, ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_REVOKED_PENDING_IDLE, tc.wantTarget)
			requireUpdateEntries(t, u.opts.Store)
			if tc.startRevoked {
				after, err := New(u.opts)
				if err != nil {
					t.Fatal(err)
				}
				requireRevokedCreate(t, after)
				requireUpdateState(t, after, ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_REVOKED_PENDING_IDLE, "1.1.0")
			}
		})
	}
}
