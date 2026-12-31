// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/go/ownsand/datapath"
)

// execRecordClock is a controllable clock for the exec dispatcher of a test
// agent, so a test crosses the exec retention boundary without waiting.
type execRecordClock struct {
	mu     sync.Mutex
	offset time.Duration
}

func (c *execRecordClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.offset)
}

// advance moves the clock forward.
func (c *execRecordClock) advance(d time.Duration) {
	c.mu.Lock()
	c.offset += d
	c.mu.Unlock()
}

// execRecordSeedMargin is how long before the retention boundary the seeded
// record stays live. It is far larger than any setup delay of a slow runner,
// so the record is still loaded when the agent is built.
const execRecordSeedMargin = time.Hour

// seedExpiringExecRecord writes an exec record that the exec retention sweep
// forgets once the clock advances past execRecordSeedMargin, so that a later
// sweep has a change to save. The record has to be loaded by the dispatcher,
// so it must not expire before the agent is built.
func seedExpiringExecRecord(t *testing.T, st *store.Store) {
	t.Helper()
	retention := datapath.OperationIDMaxAge + datapath.OperationIDMaxFuture
	record := []map[string]any{{
		"exec_id":    "0192f4b6-7c3a-7def-8abc-0123456789ab",
		"sandbox_id": "0192f4b6-7c3a-7def-8abc-0123456789ac",
		"digest":     []byte("digest"),
		"id_time":    time.Now().Add(-retention + execRecordSeedMargin),
	}}
	if err := st.SaveExecs(record); err != nil {
		t.Fatal(err)
	}
}

// newAgentWithExecRecordClock builds an agent whose dispatcher loaded the
// record of seedExpiringExecRecord, and returns the clock of the dispatcher.
func newAgentWithExecRecordClock(t *testing.T, cp *testcp.Server, st *store.Store, id *store.Identity) (*Agent, *execRecordClock) {
	t.Helper()
	seedExpiringExecRecord(t, st)
	clock := &execRecordClock{}
	a := newAgent(t, cp, st, id, func(o *Options) { o.Now = clock.now })
	t.Cleanup(a.shutdown)
	// A record that the dispatcher discarded at construction leaves the sweep
	// nothing to save, which would make the tests below pass without the
	// behavior they check.
	requireExecRecords(t, st, 1)
	return a, clock
}

// requireExecRecords fails the test unless the state directory holds exactly
// want exec records.
func requireExecRecords(t *testing.T, st *store.Store, want int) {
	t.Helper()
	var records []map[string]any
	if err := st.LoadExecs(&records); err != nil {
		t.Fatalf("load exec records: %v", err)
	}
	if len(records) != want {
		t.Fatalf("exec records = %v, want %d", records, want)
	}
}

// expireExecRecords moves the dispatcher clock past the retention of the
// record of seedExpiringExecRecord.
func expireExecRecords(clock *execRecordClock) {
	clock.advance(execRecordSeedMargin + time.Minute)
}

// TestRemovalFencesExecRecordWrites checks that the exec retention sweep
// cannot re-create execs.json after the device removal wiped the state
// directory.
func TestRemovalFencesExecRecordWrites(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	a, clock := newAgentWithExecRecordClock(t, cp, st, id)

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
	expireExecRecords(clock)
	a.Ops.Sweep()
	requireEmptyStateDir(t, st)
}

// TestFailedRemovalLiftsExecRecordFence checks that a removal that fails and
// keeps the agent enrolled lets the exec retention persist again.
func TestFailedRemovalLiftsExecRecordFence(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	a, clock := newAgentWithExecRecordClock(t, cp, st, id)

	// A canceled context fails the removal before it deletes any data.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.removeDevice(ctx); err == nil || errors.Is(err, ErrRemoved) {
		t.Fatalf("removal with a canceled context returned %v, want a failure", err)
	}
	if _, err := os.Stat(st.Path(store.IdentityFile)); err != nil {
		t.Fatalf("identity after a failed removal: %v", err)
	}

	expireExecRecords(clock)
	a.Ops.Sweep()
	requireExecRecords(t, st, 0)
}
