// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func (r *fakeRuntime) setFailures(createErr error, deleteFails int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.createErr, r.deleteFails = createErr, deleteFails
}

// retainingCreate runs a create that fails and whose VM stop keeps failing,
// so that the VM stays pending cleanup.
func (e *env) retainingCreate(cmd *ownsandv1.CreateSandboxCommand) *ownsandv1.SandboxStateEntry {
	e.t.Helper()
	e.rt.setFailures(errors.New("injected create failure"), math.MaxInt)
	e.rt.retainFailedCreate(cmd.GetSandboxId())
	entry, err := e.m.Create(context.Background(), cmd)
	if err == nil {
		e.t.Fatal("create succeeded although the runtime failed")
	}
	e.rt.setFailures(nil, math.MaxInt)
	return entry
}

// requireExhausted checks that the create is rejected by the given limit
// before the runtime starts a VM or the agent records the sandbox.
func (e *env) requireExhausted(cmd *ownsandv1.CreateSandboxCommand, message string) {
	e.t.Helper()
	starts := e.rt.startCount()
	_, err := e.m.Create(context.Background(), cmd)
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED || ce.Message != message {
		e.t.Fatalf("create over the limit = %v, want RESOURCE_EXHAUSTED %q", err, message)
	}
	if got := e.rt.startCount(); got != starts {
		e.t.Fatalf("runtime creates = %d, want %d", got, starts)
	}
	if _, ok := e.m.State(cmd.GetSandboxId()); ok {
		e.t.Fatal("rejected create left a record")
	}
}

func TestPendingFailedCreateKeepsCapacity(t *testing.T) {
	for _, tc := range []struct {
		name string
		// shape sets the resources of both the retained and the next create.
		retained, next func(*ownsandv1.CreateSandboxCommand)
		// running is created before the failed create.
		running func(*ownsandv1.CreateSandboxCommand)
		message string
	}{
		{
			name:     "vCPU",
			retained: func(c *ownsandv1.CreateSandboxCommand) { c.Resources.VcpuCount = 4 },
			message:  "device vCPU limit reached",
		},
		{
			name:     "memory",
			retained: func(c *ownsandv1.CreateSandboxCommand) { c.Resources.MemoryMib = 4096 },
			message:  "device memory limit reached",
		},
		{
			name:     "disk",
			retained: func(c *ownsandv1.CreateSandboxCommand) { c.Resources.DiskGib = 20 },
			message:  "device disk limit reached",
		},
		{
			name:     "macOS guests",
			running:  func(c *ownsandv1.CreateSandboxCommand) { c.GuestOs = ownsandv1.GuestOs_GUEST_OS_MACOS },
			retained: func(c *ownsandv1.CreateSandboxCommand) { c.GuestOs = ownsandv1.GuestOs_GUEST_OS_MACOS },
			next:     func(c *ownsandv1.CreateSandboxCommand) { c.GuestOs = ownsandv1.GuestOs_GUEST_OS_MACOS },
			message:  "two macOS guests are already running",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			command := func(shape func(*ownsandv1.CreateSandboxCommand)) *ownsandv1.CreateSandboxCommand {
				cmd := e.createCmd(1, time.Hour, time.Hour)
				if shape != nil {
					shape(cmd)
				}
				return cmd
			}
			if tc.running != nil {
				if _, err := e.m.Create(context.Background(), command(tc.running)); err != nil {
					t.Fatal(err)
				}
			}
			failed := command(tc.retained)
			entry := e.retainingCreate(failed)
			id := failed.GetSandboxId()
			rejected := func() {
				t.Helper()
				e.requireExhausted(command(tc.next), tc.message)
			}
			rejected()
			// A failing cleanup retry keeps the reservation.
			e.tickAndWait()
			rejected()
			// The acknowledgement drops the terminal record.
			e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: entry.GetRevision()})
			if _, ok := e.m.State(id); ok {
				t.Fatal("acknowledged failed create kept its record")
			}
			rejected()
			// The marker restores the reservation after a restart. The stop
			// of a running VM also fails there, so it stays counted.
			e.restart()
			rejected()
			e.tickAndWait()
			rejected()

			e.rt.setFailures(nil, 0)
			e.tickAndWait()
			if got := e.pendingCleanups(); got != 0 {
				t.Fatalf("pending clean-ups = %d, want 0", got)
			}
			if _, err := e.m.Create(context.Background(), command(tc.next)); err != nil {
				t.Fatalf("create after the confirmed cleanup: %v", err)
			}
		})
	}
}

// TestPendingFailedCreateCountsAgainstRemainingCapacity checks that the next
// create sees exactly the limits without the retained VM.
func TestPendingFailedCreateCountsAgainstRemainingCapacity(t *testing.T) {
	e := newEnv(t)
	e.retainingCreate(e.createCmd(2, time.Hour, time.Hour))
	if _, err := e.m.Create(context.Background(), e.createCmd(2, time.Hour, time.Hour)); err != nil {
		t.Fatalf("create that fits beside the retained VM: %v", err)
	}
	e.requireExhausted(e.createCmd(1, time.Hour, time.Hour), "device vCPU limit reached")
}

// TestPendingFailedCreateWithLiveRecordCountsOnce covers a failed create whose
// terminal transition could not be saved: the record stays live while the
// cleanup is pending.
func TestPendingFailedCreateWithLiveRecordCountsOnce(t *testing.T) {
	e := newEnv(t)
	id, _, restore := failCreateSave(t, e, func(id string) func() { return blockCleanupMarkerSave(t, e.st, id) })
	defer restore()
	e.rt.setFailures(nil, 0)
	e.rt.createStarted, e.rt.block = nil, nil
	if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_CREATING || e.pendingCleanups() != 1 {
		t.Fatalf("state = %v, pending = %d, want CREATING with a pending cleanup", state, e.pendingCleanups())
	}
	if _, err := e.m.Create(context.Background(), e.createCmd(3, time.Hour, time.Hour)); err != nil {
		t.Fatalf("create beside one live record: %v", err)
	}
}

// TestEmptyCleanupMarkerTakesAllocationFromRecord covers a marker that an
// earlier agent wrote without content.
func TestEmptyCleanupMarkerTakesAllocationFromRecord(t *testing.T) {
	e := newEnv(t)
	cmd := e.createCmd(4, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	entry := e.retainingCreate(cmd)
	marker := e.st.Path(store.SandboxesDir, id+".cleanup")
	if err := store.WriteFileAtomic(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.restart()
	e.requireExhausted(e.createCmd(1, time.Hour, time.Hour), "device vCPU limit reached")
	var saved allocation
	if err := e.st.LoadSandboxCleanup(id, &saved); err != nil || saved.VCPUCount != 4 {
		t.Fatalf("rewritten marker = %+v, %v", saved, err)
	}
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: entry.GetRevision()})
	e.restart()
	e.requireExhausted(e.createCmd(1, time.Hour, time.Hour), "device vCPU limit reached")
}
