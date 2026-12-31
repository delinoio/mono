// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// failingConfirmRemoval fails every ConfirmRemoval call until allow is set,
// like a control plane outage during the removal.
type failingConfirmRemoval struct {
	ownsandv1connect.AgentServiceClient
	allow    atomic.Bool
	attempts atomic.Int64
}

func (g *failingConfirmRemoval) ConfirmRemoval(ctx context.Context, req *connect.Request[ownsandv1.ConfirmRemovalRequest]) (*connect.Response[ownsandv1.ConfirmRemovalResponse], error) {
	g.attempts.Add(1)
	if !g.allow.Load() {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("simulated control plane outage"))
	}
	return g.AgentServiceClient.ConfirmRemoval(ctx, req)
}

// waitStatusRenewed waits until status.json exists and has been renewed
// after since: the file holds this device and an UpdatedAt later than since.
// It returns the UpdatedAt of the renewed file.
func waitStatusRenewed(t *testing.T, st *store.Store, deviceID string, since time.Time) time.Time {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var s Status
		err := st.LoadStatus(&s)
		if err == nil && s.DeviceID == deviceID && s.UpdatedAt.After(since) {
			return s.UpdatedAt
		}
		if time.Now().After(deadline) {
			t.Fatalf("status.json was not written or renewed after %v during the removal confirmation retries (last read: %+v, %v)", since, s, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func requireNoStatusFile(t *testing.T, st *store.Store) {
	t.Helper()
	if _, err := os.Stat(st.Path(store.StatusFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("status.json after the removal: %v, want absent", err)
	}
}

// While the confirmation retries in the process that received the removal
// notice, status.json is present and renewed after the local wipe deleted it.
// A confirmed removal still leaves only the empty enrollment lock file, and
// no later write re-creates the status file.
func TestRemovalRenewsStatusWhileConfirmationRetries(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"cleanup-command", "authenticate-notice"} {
		t.Run(name, func(t *testing.T) {
			cp := testcp.New(t)
			st, id := enrollDevice(t, cp)
			confirm := &failingConfirmRemoval{}
			a := newAgent(t, cp, st, id, func(o *Options) {
				confirm.AgentServiceClient = o.Control.Agent
				o.Control.Agent = confirm
			})
			a.statusInterval = 20 * time.Millisecond
			h := startAgent(t, cp, st, id, a)
			h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReportPage().GetReport() != nil })
			h.requestDeviceRemoval(name == "authenticate-notice")

			// The wipe has finished when the clean-up is recorded; wait for the
			// retrying confirmation, then require a status file written after it.
			deadline := time.Now().Add(10 * time.Second)
			for confirm.attempts.Load() < 2 {
				if time.Now().After(deadline) {
					t.Fatal("agent did not retry the removal confirmation")
				}
				time.Sleep(5 * time.Millisecond)
			}
			if state := loadAgentState(t, st, "removal in progress"); !state.Removal.CleanupDone || state.Removal.Confirmed {
				t.Fatalf("removal record during the retries: %+v", state.Removal)
			}
			first := waitStatusRenewed(t, st, id.DeviceID, time.Time{})
			waitStatusRenewed(t, st, id.DeviceID, first)

			confirm.allow.Store(true)
			h.requireRunResult(ErrRemoved)
			requireEmptyStateDir(t, st)
			// No late renewal re-creates the file after the final deletion.
			time.Sleep(100 * time.Millisecond)
			requireEmptyStateDir(t, st)
			requireNoStatusFile(t, st)
		})
	}
}

// A restarted agent that continues an interrupted removal runs no statusLoop:
// the removal itself writes status.json and renews it while the confirmation
// retries, whether or not the earlier process finished the local clean-up.
func TestInterruptedRemovalRenewsStatusWhileConfirmationRetries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		cleanupDone bool
	}{{"cleanup-pending", false}, {"cleanup-done", true}} {
		t.Run(tc.name, func(t *testing.T) {
			cp := testcp.New(t)
			st, id := enrollDevice(t, cp)
			if _, err := st.UpdateAgent(func(s *store.AgentState) error {
				s.Removal = store.RemovalRecord{NoticeReceived: true, CleanupDone: tc.cleanupDone}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			// An earlier process left a stale status file only when its wipe
			// had not run; the wipe deletes it.
			if err := st.SaveStatus(Status{DeviceID: id.DeviceID, UpdatedAt: time.Now().Add(-time.Hour)}); err != nil {
				t.Fatal(err)
			}
			if tc.cleanupDone {
				if err := os.Remove(st.Path(store.StatusFile)); err != nil {
					t.Fatal(err)
				}
			}
			cp.MarkRemoved(id.DeviceID)
			confirm := &failingConfirmRemoval{}
			a := newAgent(t, cp, st, id, func(o *Options) {
				confirm.AgentServiceClient = o.Control.Agent
				o.Control.Agent = confirm
			})
			a.statusInterval = 20 * time.Millisecond
			h := startAgent(t, cp, st, id, a)

			first := waitStatusRenewed(t, st, id.DeviceID, time.Now().Add(-time.Minute))
			waitStatusRenewed(t, st, id.DeviceID, first)

			confirm.allow.Store(true)
			h.requireRunResult(ErrRemoved)
			requireEmptyStateDir(t, st)
			time.Sleep(100 * time.Millisecond)
			requireEmptyStateDir(t, st)
			requireNoStatusFile(t, st)
		})
	}
}

// A restarted agent that continues an interrupted removal runs no statusLoop,
// and an attempt whose local clean-up fails ends the process. Each attempt
// writes status.json, so a device that stays enrolled across the service
// manager's restarts reports a fresh status.
func TestInterruptedRemovalRenewsStatusAcrossFailedCleanups(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)

	// A failed create that keeps its VM gives the removal a sandbox whose
	// deletion fails.
	var rt *retainedCreateRuntime
	seed := newAgent(t, cp, st, id, func(o *Options) {
		rt = &retainedCreateRuntime{Runtime: o.Runtime, failDeletes: 4}
		o.Runtime = rt
	})
	sandboxID, _ := uuidv7.NewString()
	seed.Sandboxes.SetLimits(limits)
	if _, err := seed.Sandboxes.Create(t.Context(), createCommand(sandboxID).GetCreateSandbox()); err == nil {
		t.Fatal("create succeeded, want the injected failure")
	}
	seed.shutdown()

	lastConnected := time.Now().Add(-2 * time.Hour).UTC()
	previous := time.Now().Add(-time.Hour)
	if err := st.SaveStatus(Status{DeviceID: id.DeviceID, LastConnected: lastConnected, UpdatedAt: previous}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateAgent(func(s *store.AgentState) error {
		s.Removal = store.RemovalRecord{NoticeReceived: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cp.MarkRemoved(id.DeviceID)

	restart := func(o *Options) { o.Runtime = rt }
	failed := 0
	for ; ; failed++ {
		h := startAgent(t, cp, st, id, newAgent(t, cp, st, id, restart))
		var err error
		select {
		case err = <-h.errc:
		case <-time.After(30 * time.Second):
			t.Fatal("the removal attempt did not return")
		}
		if errors.Is(err, ErrRemoved) {
			break
		}
		if err == nil || failed > 10 {
			t.Fatalf("removal attempt %d = %v, want a failed clean-up", failed+1, err)
		}
		if state := loadAgentState(t, st, "after a failed clean-up"); !state.Removal.NoticeReceived || state.Removal.CleanupDone {
			t.Fatalf("removal record after a failed clean-up: %+v", state.Removal)
		}
		var s Status
		if err := st.LoadStatus(&s); err != nil {
			t.Fatal(err)
		}
		if s.DeviceID != id.DeviceID || !s.UpdatedAt.After(previous) || !s.LastConnected.Equal(lastConnected) {
			t.Fatalf("status after failed attempt %d = %+v, want one newer than %v", failed+1, s, previous)
		}
		previous = s.UpdatedAt
	}
	if failed < 2 {
		t.Fatalf("failed clean-up attempts = %d, want successive failures", failed)
	}
	requireEmptyStateDir(t, st)
	requireNoStatusFile(t, st)
}
