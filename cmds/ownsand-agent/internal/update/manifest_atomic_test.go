// SPDX-License-Identifier: FSL-1.1-ALv2

package update

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func loadAgent(t *testing.T, st *store.Store) *store.AgentState {
	t.Helper()
	a, err := st.LoadAgent()
	if err != nil || a == nil {
		t.Fatalf("load agent state: %+v %v", a, err)
	}
	return a
}

// A verified manifest decision is saved as one unit: the checkpoint and the
// running-version decision agree in the store and after a restart.
func TestManifestCheckpointAndRevocationAgree(t *testing.T) {
	revoking := newRelease(t, nil)
	clearing := newRelease(t, func(m *Manifest, _ *[]byte) {
		m.Sequence = 2
		m.RevokedVersions = nil
	})
	u, _, _ := newUpdater(t, revoking, "0.9.0", &atomic.Bool{}, revoking.pub, clearing.pub)
	if err := update(u, "1.1.0", true); err != nil {
		t.Fatal(err)
	}
	a := loadAgent(t, u.opts.Store)
	if a.ReleaseManifest == nil || a.ReleaseManifest.Sequence != 1 {
		t.Fatalf("checkpoint after revocation: %+v", a.ReleaseManifest)
	}
	if a.RunningRevocation == nil || a.RunningRevocation.Version != "0.9.0" || a.RunningRevocation.TargetVersion != "1.1.0" {
		t.Fatalf("revocation after acceptance: %+v", a.RunningRevocation)
	}
	restarted, err := New(u.opts)
	if err != nil {
		t.Fatal(err)
	}
	requireRevokedCreate(t, restarted)
	requireUpdateState(t, restarted, ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_REVOKED_PENDING_IDLE, "1.1.0")

	// A newer manifest that no longer revokes the version clears the decision
	// in the same write that advances the checkpoint.
	u.opts.ManifestURL = clearing.srv.URL + "/manifest.json"
	u.opts.HTTP = clearing.srv.Client()
	u.opts.Keys = nil
	u.opts.Keys = append(u.opts.Keys, clearing.pub)
	if err := update(u, "1.1.0", false); err != nil {
		t.Fatal(err)
	}
	a = loadAgent(t, u.opts.Store)
	if a.ReleaseManifest == nil || a.ReleaseManifest.Sequence != 2 || a.RunningRevocation != nil {
		t.Fatalf("after clearing manifest: checkpoint %+v revocation %+v", a.ReleaseManifest, a.RunningRevocation)
	}
	restarted, err = New(u.opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.BeginCreate(); err != nil {
		t.Fatalf("create after the revocation was cleared: %v", err)
	}
}

// A command that a newer command superseded while it downloaded the manifest
// still advances the checkpoint, but it cannot save a running-version decision
// or close the create gate that the newer command left open.
func TestSupersededCommandCannotOverwriteDecision(t *testing.T) {
	r := newRelease(t, nil)
	busy := &atomic.Bool{}
	busy.Store(true)
	u, _, _ := newUpdater(t, r, "0.9.0", busy)
	gate := newGateTransport(t, r.srv.Client().Transport)
	gate.path = "/manifest.json"
	u.opts.HTTP = &http.Client{Transport: gate}

	older := u.NextOrder()
	done, _ := startUpdateWorker(t, u, &ownsandv1.UpdateAgentCommand{TargetVersion: "1.1.0", RevocationRecovery: true}, older)
	gate.awaitStartedOrEnd(t, done)
	if err := u.WithdrawOrdered(u.NextOrder()); err != nil {
		t.Fatalf("newer withdrawal: %v", err)
	}
	gate.open()
	if err := awaitDone(t, done); !errors.Is(err, ErrSuperseded) {
		t.Fatalf("superseded command finished with %v", err)
	}
	a := loadAgent(t, u.opts.Store)
	if a.ReleaseManifest == nil || a.ReleaseManifest.Sequence != 1 {
		t.Fatalf("checkpoint of the superseded command: %+v", a.ReleaseManifest)
	}
	if a.RunningRevocation != nil {
		t.Fatalf("superseded command saved a decision: %+v", a.RunningRevocation)
	}
	if _, err := u.BeginCreate(); err != nil {
		t.Fatalf("superseded command closed the create gate: %v", err)
	}
}

// Rejected manifests never touch a saved running-version decision.
func TestRejectedManifestKeepsSavedRevocation(t *testing.T) {
	revoking := newRelease(t, nil)
	older := newRelease(t, func(m *Manifest, _ *[]byte) { m.Sequence = 0; m.RevokedVersions = nil })
	u, _, _ := newUpdater(t, revoking, "0.9.0", &atomic.Bool{}, revoking.pub, older.pub)
	if err := update(u, "1.1.0", true); err != nil {
		t.Fatal(err)
	}
	u.opts.ManifestURL = older.srv.URL + "/manifest.json"
	u.opts.HTTP = older.srv.Client()
	if err := update(u, "1.1.0", false); !errors.Is(err, ErrManifestNoSequence) {
		t.Fatalf("sequence 0 manifest: %v", err)
	}
	a := loadAgent(t, u.opts.Store)
	if a.RunningRevocation == nil || a.ReleaseManifest == nil || a.ReleaseManifest.Sequence != 1 {
		t.Fatalf("rejected manifest changed the store: %+v %+v", a.ReleaseManifest, a.RunningRevocation)
	}
	requireRevokedCreate(t, u)
}

// recordAgentWrites makes the store reject every agent.json write after the
// first and keeps the content of each attempt, including a rejected one. A
// write in two steps therefore fails the update instead of passing.
func recordAgentWrites(t *testing.T, st *store.Store) *[]store.AgentState {
	t.Helper()
	var attempts []store.AgentState
	t.Cleanup(st.SetAgentWriteHookForTest(func(data []byte) error {
		var a store.AgentState
		if err := json.Unmarshal(data, &a); err != nil {
			t.Errorf("decode the agent.json write: %v", err)
		}
		attempts = append(attempts, a)
		if len(attempts) > 1 {
			return errors.New("agent.json written more than once")
		}
		return nil
	}))
	return &attempts
}

// The checkpoint and the running-version decision are one agent.json write:
// exactly one attempt saves the sequence, the digest, the revoked version and
// the recovery target, and the store rejects any other attempt.
func TestCheckpointAndRevocationAreOneAgentWrite(t *testing.T) {
	r := newRelease(t, nil)
	u, _, _ := newUpdater(t, r, "0.9.0", &atomic.Bool{})
	attempts := recordAgentWrites(t, u.opts.Store)
	if err := update(u, "1.1.0", true); err != nil {
		t.Fatal(err)
	}
	if len(*attempts) != 1 {
		t.Fatalf("agent.json write attempts: %d, want 1", len(*attempts))
	}
	for name, a := range map[string]store.AgentState{"observed write": (*attempts)[0], "saved file": *loadAgent(t, u.opts.Store)} {
		if a.ReleaseManifest == nil || a.ReleaseManifest.Sequence != 1 || a.ReleaseManifest.SHA256 == "" {
			t.Fatalf("%s checkpoint: %+v", name, a.ReleaseManifest)
		}
		if a.RunningRevocation == nil || a.RunningRevocation.Version != "0.9.0" || a.RunningRevocation.TargetVersion != "1.1.0" {
			t.Fatalf("%s revocation: %+v", name, a.RunningRevocation)
		}
	}
	requireRevokedCreate(t, u)
}

// A rejected combined write saves neither part and still closes the create
// gate for the running process.
func TestCombinedWriteFailureSavesNothingAndClosesGate(t *testing.T) {
	r := newRelease(t, nil)
	u, _, _ := newUpdater(t, r, "0.9.0", &atomic.Bool{})
	sentinel := errors.New("injected agent.json write failure")
	attempts := 0
	t.Cleanup(u.opts.Store.SetAgentWriteHookForTest(func([]byte) error {
		attempts++
		if attempts == 1 {
			return sentinel
		}
		return nil
	}))
	err := update(u, "1.1.0", true)
	if !errors.Is(err, sentinel) || !strings.Contains(err.Error(), "running-version revocation") {
		t.Fatalf("update error: %v", err)
	}
	if attempts != 1 {
		t.Fatalf("agent.json write attempts: %d, want 1", attempts)
	}
	requireRevokedCreate(t, u)
	a, err := u.opts.Store.LoadAgent()
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if a != nil && (a.ReleaseManifest != nil || a.RunningRevocation != nil) {
		t.Fatalf("partial write: %+v %+v", a.ReleaseManifest, a.RunningRevocation)
	}
}
