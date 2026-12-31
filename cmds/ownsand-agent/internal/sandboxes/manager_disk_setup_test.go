// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"slices"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestDiskSetupCompleteSandboxIDs checks that a base-image create is listed
// only after its runtime create returned, and only while it is still CREATING.
func TestDiskSetupCompleteSandboxIDs(t *testing.T) {
	t.Parallel()
	const timeout = 5 * time.Second
	e := newEnv(t)
	e.rt.block = make(chan struct{})
	e.rt.createStarted = make(chan struct{})
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()

	// The hook runs under m.mu after the running record was saved, when the
	// runtime create has returned but the sandbox is still published CREATING.
	var listedAfterSetup []string
	e.m.afterRunningSave = func() {
		e.m.afterRunningSave = nil
		listedAfterSetup = e.m.diskSetupCompleteLocked()
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.m.Create(t.Context(), cmd)
		done <- err
	}()
	select {
	case <-e.rt.createStarted:
	case <-time.After(timeout):
		t.Fatal("the runtime create did not start")
	}
	if ids := e.m.DiskSetupCompleteSandboxIDs(); len(ids) != 0 {
		t.Fatalf("listed %v while the runtime create runs, want none", ids)
	}
	close(e.rt.block)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("create: %v", err)
		}
	case <-time.After(timeout):
		t.Fatal("the create did not finish")
	}
	if !slices.Equal(listedAfterSetup, []string{id}) {
		t.Fatalf("listed %v after the runtime create returned, want [%s]", listedAfterSetup, id)
	}
	if got := e.m.sandboxes[id].rec.State; got != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("state = %v, want RUNNING", got)
	}
	if ids := e.m.DiskSetupCompleteSandboxIDs(); len(ids) != 0 {
		t.Fatalf("listed %v for a RUNNING sandbox, want none", ids)
	}
}
