// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/go/ownsand/datapath"
)

// seedExpiringExecRecord writes an exec record that the exec retention
// sweep forgets shortly after the call, so that a later sweep has a change to
// save. The record has to be loaded by the dispatcher, so it must not expire
// before the agent is built.
func seedExpiringExecRecord(t *testing.T, st *store.Store) {
	t.Helper()
	retention := datapath.OperationIDMaxAge + datapath.OperationIDMaxFuture
	record := []map[string]any{{
		"exec_id":    "0192f4b6-7c3a-7def-8abc-0123456789ab",
		"sandbox_id": "0192f4b6-7c3a-7def-8abc-0123456789ac",
		"digest":     []byte("digest"),
		"id_time":    time.Now().Add(-retention + 3*time.Second),
	}}
	if err := st.SaveExecs(record); err != nil {
		t.Fatal(err)
	}
}

// waitExecRecordsExpired waits until the record of seedExpiringExecRecord is
// old enough for the next retention sweep to forget it.
func waitExecRecordsExpired(t *testing.T) {
	t.Helper()
	time.Sleep(3500 * time.Millisecond)
}

// TestRemovalFencesExecRecordWrites checks that the exec retention sweep
// cannot re-create execs.json after the device removal wiped the state
// directory.
func TestRemovalFencesExecRecordWrites(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	seedExpiringExecRecord(t, st)
	a := newAgent(t, cp, st, id, nil)
	t.Cleanup(a.shutdown)

	cp.MarkRemoved(id.DeviceID)
	removed := make(chan error, 1)
	go func() { removed <- a.removeDevice(context.Background()) }()
	select {
	case err := <-removed:
		if !errors.Is(err, ErrRemoved) {
			t.Fatalf("removal returned %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("removal did not finish")
	}
	requireEmptyStateDir(t, st)

	// Run keeps the sweep going until the process exits, so a sweep can
	// still run after the final deletion. It must write nothing.
	waitExecRecordsExpired(t)
	a.Ops.Sweep()
	requireEmptyStateDir(t, st)
}

// TestFailedRemovalLiftsExecRecordFence checks that a removal that fails and
// keeps the agent enrolled lets the exec retention persist again.
func TestFailedRemovalLiftsExecRecordFence(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	seedExpiringExecRecord(t, st)
	a := newAgent(t, cp, st, id, nil)
	t.Cleanup(a.shutdown)

	// A canceled context fails the removal before it deletes any data.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.removeDevice(ctx); err == nil || errors.Is(err, ErrRemoved) {
		t.Fatalf("removal with a canceled context returned %v, want a failure", err)
	}
	if _, err := os.Stat(st.Path(store.IdentityFile)); err != nil {
		t.Fatalf("identity after a failed removal: %v", err)
	}

	waitExecRecordsExpired(t)
	a.Ops.Sweep()
	var records []map[string]any
	if err := st.LoadExecs(&records); err != nil {
		t.Fatalf("exec records after the sweep of an enrolled device: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("exec records after the sweep = %v, want none", records)
	}
}
