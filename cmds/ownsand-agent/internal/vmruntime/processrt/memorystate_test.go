// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// memoryStateFixture is one sandbox whose runtime can be replaced like the
// agent process that owns it.
type memoryStateFixture struct {
	t        *testing.T
	vmsDir   string
	stateDir string
	spec     vmruntime.Spec
}

func newMemoryStateFixture(t *testing.T) *memoryStateFixture {
	t.Helper()
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	vmsDir := t.TempDir()
	return &memoryStateFixture{t: t, vmsDir: vmsDir, stateDir: filepath.Join(t.TempDir(), id, "memory-state"),
		spec: vmruntime.Spec{SandboxID: id, Dir: filepath.Join(vmsDir, id), GuestOS: hostGuestOS, BaseImage: hostBaseImage}}
}

func (f *memoryStateFixture) runtime(hooks MemoryStateHooks) *Runtime {
	f.t.Helper()
	rt, err := NewWithOptions(Options{GuestBinary: guestBinary, VMsDir: f.vmsDir, MemoryStateHooks: hooks,
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil))})
	if err != nil {
		f.t.Fatal(err)
	}
	closeRuntimeOnCleanup(f.t, rt)
	return rt
}

func (f *memoryStateFixture) create(rt *Runtime) vmruntime.VM {
	f.t.Helper()
	v, err := rt.Create(context.Background(), f.spec)
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

func requireExited(t *testing.T, v vmruntime.VM, want bool) {
	t.Helper()
	select {
	case <-v.Exited():
		if !want {
			t.Fatal("the VM exited")
		}
	default:
		if want {
			t.Fatal("the VM did not exit")
		}
	}
}

func requireReady(t *testing.T, v vmruntime.VM) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := guestclient.New(v.Dial)
	defer client.Close()
	if _, err := client.CheckReady(ctx); err != nil {
		t.Fatalf("guest helper: %v", err)
	}
}

func TestMemoryStatePauseKeepsProcesses(t *testing.T) {
	f := newMemoryStateFixture(t)
	rt := f.runtime(MemoryStateHooks{})
	if !vmruntime.OffersMemoryStatePause(rt.Capabilities(context.Background()).Checks) {
		t.Fatal("the runtime does not offer the memory-state pause")
	}
	v := f.create(rt)
	shell, sleeper := startWorker(t, v)
	info, err := rt.PauseToMemoryState(context.Background(), v, f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	requireExited(t, v, true)
	if size, ok := rt.HasCompleteSavedState(f.stateDir); !ok || size != info.SizeBytes || size == 0 {
		t.Fatalf("saved state = %d, %v, want %d", size, ok, info.SizeBytes)
	}
	if ids, err := rt.Running(context.Background()); err != nil || len(ids) != 0 {
		t.Fatalf("running = %v, %v", ids, err)
	}
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "paused worker", pid, "T")
	}
	dst := filepath.Join(t.TempDir(), "content")
	if info, err := rt.SnapshotFromSavedState(context.Background(), f.spec, f.stateDir, dst); err != nil || info.HasMemoryState {
		t.Fatalf("snapshot = %+v, %v", info, err)
	}

	restored, err := rt.RestoreFromMemoryState(context.Background(), f.spec, f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	requireExited(t, v, true)
	requireExited(t, restored, false)
	requireReady(t, restored)
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "resumed worker", pid, "S", "R")
	}
	if _, err := os.Stat(f.stateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("saved state after the restore: %v", err)
	}
	if ids, _ := rt.Running(context.Background()); !slices.Equal(ids, []string{f.spec.SandboxID}) {
		t.Fatalf("running = %v", ids)
	}
	if err := rt.Delete(context.Background(), f.spec.SandboxID); err != nil {
		t.Fatal(err)
	}
	requireExited(t, restored, true)
}

func TestMemoryStateSurvivesTheAgentProcess(t *testing.T) {
	f := newMemoryStateFixture(t)
	first := f.runtime(MemoryStateHooks{})
	v := f.create(first)
	file := filepath.Join(f.spec.Dir, rootDir, "kept.txt")
	if err := os.WriteFile(file, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	shell, _ := startWorker(t, v)
	if _, err := first.PauseToMemoryState(context.Background(), v, f.stateDir); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	waitState(t, "worker after the agent ended", shell, "")
	second := f.runtime(MemoryStateHooks{})
	if ids, err := second.Running(context.Background()); err != nil || len(ids) != 0 {
		t.Fatalf("running = %v, %v", ids, err)
	}
	restored, err := second.RestoreFromMemoryState(context.Background(), f.spec, f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	requireReady(t, restored)
	if b, err := os.ReadFile(file); err != nil || string(b) != "kept" {
		t.Fatalf("file = %q, %v", b, err)
	}
	if restored.RestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE {
		t.Fatalf("restore path = %v", restored.RestorePath())
	}
	// The restored sandbox pauses again.
	if _, err := second.PauseToMemoryState(context.Background(), restored, f.stateDir); err != nil {
		t.Fatal(err)
	}
	requireExited(t, restored, true)
}

func TestMemoryStateFailures(t *testing.T) {
	injected := errors.New("injected")
	f := newMemoryStateFixture(t)
	hooks := MemoryStateHooks{Save: func(string) error { return injected }}
	rt := f.runtime(hooks)
	v := f.create(rt)
	if _, err := rt.PauseToMemoryState(context.Background(), v, f.stateDir); !errors.Is(err, injected) || errors.Is(err, vmruntime.ErrStateUncertain) {
		t.Fatalf("failed save = %v", err)
	}
	requireExited(t, v, false)
	requireReady(t, v)
	if _, ok := rt.HasCompleteSavedState(f.stateDir); ok {
		t.Fatal("a failed save left a complete state")
	}

	rt.hooks = MemoryStateHooks{Restore: func(string) error { return injected }}
	if _, err := rt.RestoreFromMemoryState(context.Background(), f.spec, f.stateDir); !errors.Is(err, vmruntime.ErrIncompleteSavedState) {
		t.Fatalf("restore without a state = %v", err)
	}
	if _, err := rt.PauseToMemoryState(context.Background(), v, f.stateDir); err != nil {
		t.Fatal(err)
	}
	other := f.spec
	other.SandboxID = "other"
	if _, err := rt.RestoreFromMemoryState(context.Background(), other, f.stateDir); err == nil {
		t.Fatal("the state of another sandbox was restored")
	}
	if _, ok := rt.HasCompleteSavedState(f.stateDir); !ok {
		t.Fatal("a rejected restore used the state")
	}
	if _, err := rt.RestoreFromMemoryState(context.Background(), f.spec, f.stateDir); !errors.Is(err, injected) {
		t.Fatalf("failed restore = %v", err)
	}
	if _, ok := rt.HasCompleteSavedState(f.stateDir); ok {
		t.Fatal("a failed restore left a complete state")
	}
	if err := rt.Delete(context.Background(), f.spec.SandboxID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.spec.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sandbox files after the delete: %v", err)
	}
}

// A frozen helper that died cannot be restored, also not by a new helper on
// the same files.
func TestMemoryStateOfDeadHelper(t *testing.T) {
	f := newMemoryStateFixture(t)
	rt := f.runtime(MemoryStateHooks{})
	v := f.create(rt)
	if _, err := rt.PauseToMemoryState(context.Background(), v, f.stateDir); err != nil {
		t.Fatal(err)
	}
	<-killHelperAndWait(t, rt, v).exited
	if _, err := rt.RestoreFromMemoryState(context.Background(), f.spec, f.stateDir); !errors.Is(err, errNoFrozenProcess) {
		t.Fatalf("restore = %v, want %v", err, errNoFrozenProcess)
	}
}
