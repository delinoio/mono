// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"os"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/unavailable"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// reopen replaces the manager with one that uses rt on the same store, like
// an agent restart whose binary has another runtime.
func (e *env) reopen(rt vmruntime.Runtime) {
	e.t.Helper()
	e.m.Close()
	m, err := New(e.t.Context(), Options{
		Store:   e.st,
		Runtime: rt,
		Now:     e.clk.Now,
		FreeDisk: func() (int64, error) {
			return 1 << 50, nil
		},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	m.SetOutbox(e.out)
	m.SetExecTracker(e.ex)
	e.m = m
	e.t.Cleanup(m.Close)
}

func (e *env) fallbackRuntime() vmruntime.Runtime {
	return unavailable.New(config.RuntimeKindVirtualization, "virtualization-framework", "built without cgo", e.st.Path(store.VMsDir))
}

// A fallback runtime cannot remove runtime files, so a restart with it keeps
// a live record live and a failed-create cleanup pending. A later capable
// runtime then completes both.
func TestFallbackRuntimeRestartKeepsUnfinishedCleanup(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	live := e.create(time.Hour, time.Hour).GetSandboxId()
	failed := retainedFailedCreate(t, e, true)
	liveDir := e.st.Path(store.VMsDir, live)
	if err := os.MkdirAll(liveDir, 0o700); err != nil {
		t.Fatal(err)
	}

	e.reopen(e.fallbackRuntime())
	if endReason(e.m, live) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
		t.Fatalf("fallback runtime ended the live record with files on disk: %v", endReason(e.m, live))
	}
	if got := e.pendingCleanups(); got != 1 {
		t.Fatalf("pending cleanups after fallback restart = %d, want 1", got)
	}
	e.tickAndWait()
	if got := e.pendingCleanups(); got != 1 {
		t.Fatalf("pending cleanups after fallback tick = %d, want 1", got)
	}

	capable := newFakeRuntime(t)
	capable.files[live] = true
	capable.files[failed] = true
	e.reopen(capable)
	if endReason(e.m, live) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("capable runtime did not end the live record: %v", endReason(e.m, live))
	}
	if capable.hasFiles(live) || capable.hasFiles(failed) || e.pendingCleanups() != 0 {
		t.Fatal("capable runtime did not complete the unfinished cleanup")
	}
}

// With no runtime files on disk, the fallback runtime confirms the cleanup,
// so a failed create does not stay pending forever.
func TestFallbackRuntimeCompletesCleanupWithoutFiles(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	failed := retainedFailedCreate(t, e, true)
	if err := os.RemoveAll(e.st.Path(store.VMsDir, failed)); err != nil {
		t.Fatal(err)
	}
	e.reopen(e.fallbackRuntime())
	if got := e.pendingCleanups(); got != 0 {
		t.Fatalf("pending cleanups = %d, want 0 once the files are confirmed absent", got)
	}
}
