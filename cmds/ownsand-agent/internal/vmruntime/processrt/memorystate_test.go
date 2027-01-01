// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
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
	// logs receives the logs of the runtimes, when set.
	logs io.Writer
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
	logs := f.logs
	if logs == nil {
		logs = io.Discard
	}
	rt, err := NewWithOptions(Options{GuestBinary: guestBinary, VMsDir: f.vmsDir, MemoryStateHooks: hooks,
		Logger: slog.New(slog.NewJSONHandler(logs, nil))})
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
	t.Parallel()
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
	if size, err := rt.CheckSavedState(f.stateDir); err != nil || size != info.SizeBytes || size == 0 {
		t.Fatalf("saved state = %d, %v, want %d", size, err, info.SizeBytes)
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
	t.Parallel()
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
	t.Parallel()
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
	if _, err := rt.CheckSavedState(f.stateDir); !errors.Is(err, vmruntime.ErrIncompleteSavedState) {
		t.Fatalf("failed save left state that is not incomplete: %v", err)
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
	if _, err := rt.CheckSavedState(f.stateDir); err != nil {
		t.Fatalf("a rejected restore used the state: %v", err)
	}
	if _, err := rt.RestoreFromMemoryState(context.Background(), f.spec, f.stateDir); !errors.Is(err, injected) {
		t.Fatalf("failed restore = %v", err)
	}
	if _, err := rt.CheckSavedState(f.stateDir); !errors.Is(err, vmruntime.ErrIncompleteSavedState) {
		t.Fatalf("failed restore left state that is not incomplete: %v", err)
	}
	if err := rt.Delete(context.Background(), f.spec.SandboxID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.spec.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sandbox files after the delete: %v", err)
	}
}

// pauseAndEndAgent leaves a sandbox that an earlier agent process paused, and
// returns the runtime of the next process, which tracks no VM.
func (f *memoryStateFixture) pauseAndEndAgent() *Runtime {
	f.t.Helper()
	first := f.runtime(MemoryStateHooks{})
	v := f.create(first)
	if _, err := first.PauseToMemoryState(context.Background(), v, f.stateDir); err != nil {
		f.t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		f.t.Fatal(err)
	}
	return f.runtime(MemoryStateHooks{})
}

func (f *memoryStateFixture) requireRestored(rt *Runtime) {
	f.t.Helper()
	restored, err := rt.RestoreFromMemoryState(context.Background(), f.spec, f.stateDir)
	if err != nil {
		f.t.Fatal(err)
	}
	requireReady(f.t, restored)
}

// hasSocketDirKeptWarning reports whether the logs warn that the socket
// directory socketDir of sandboxID was kept.
func (c *logCapture) hasSocketDirKeptWarning(t *testing.T, sandboxID, socketDir string) bool {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, line := range bytes.Split(c.buf.Bytes(), []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec struct {
			Level     string `json:"level"`
			Msg       string `json:"msg"`
			SandboxID string `json:"sandbox_id"`
			SocketDir string `json:"socket_dir"`
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatalf("parse log line %q: %v", line, err)
		}
		if rec.Level == "WARN" && strings.HasPrefix(rec.Msg, "process sandbox socket directory kept:") &&
			rec.SandboxID == sandboxID && rec.SocketDir == socketDir {
			return true
		}
	}
	return false
}

// A damaged socket-dir record can name any osb- directory, so a restore removes
// only a directory that the sandbox owns, as Delete does.
func TestMemoryStateRestoreKeepsSocketDirectoryTheSandboxDoesNotOwn(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(t *testing.T, socketDir string)
	}{
		{"no marker with other data", func(*testing.T, string) {}},
		{"marker of another sandbox", func(t *testing.T, socketDir string) {
			writeFile(t, filepath.Join(socketDir, socketOwnerFile), "0192f4b6-7c3a-7def-8abc-000000000002")
			writeFile(t, filepath.Join(socketDir, guestSocketName), "")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newMemoryStateFixture(t)
			logs := &logCapture{}
			f.logs = logs
			second := f.pauseAndEndAgent()
			socketDir := newOsbDir(t)
			writeFile(t, filepath.Join(socketDir, "user-data.txt"), "keep me")
			tc.setup(t, socketDir)
			writeRawSocketRecord(t, f.spec.Dir, socketDir)

			f.requireRestored(second)

			if b, err := os.ReadFile(filepath.Join(socketDir, "user-data.txt")); err != nil || string(b) != "keep me" {
				t.Fatalf("file of the kept directory = %q, %v", b, err)
			}
			if !logs.hasSocketDirKeptWarning(t, f.spec.SandboxID, socketDir) {
				t.Fatal("no warning names the sandbox and the kept directory")
			}
		})
	}
}

func TestMemoryStateRestoreRemovesOwnedSocketDirectory(t *testing.T) {
	t.Parallel()
	f := newMemoryStateFixture(t)
	second := f.pauseAndEndAgent()
	socketDir := newOsbDir(t)
	if err := recordSocketDir(f.spec.Dir, socketDir); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(socketDir, guestSocketName), "")

	f.requireRestored(second)

	mustNotExist(t, socketDir)
	// Only macOS records a socket directory for the new helper.
	if recorded, err := recordedSocketDir(f.spec.Dir); err != nil || (runtime.GOOS == "darwin" && (recorded == "" || recorded == socketDir)) {
		t.Fatalf("socket-dir record after the restore = %q, %v", recorded, err)
	}
}

func TestMemoryStateRestoreIgnoresSocketRecordThatNamesNoSocketDirectory(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// record returns the record to write, or "" for none, and the file
		// that must stay.
		record func(t *testing.T) (record, kept string)
	}{
		{"missing", func(t *testing.T) (string, string) {
			kept := filepath.Join(newOsbDir(t), "user-data.txt")
			writeFile(t, kept, "keep me")
			return "", kept
		}},
		{"relative path", func(t *testing.T) (string, string) {
			socketDir := newOsbDir(t)
			kept := filepath.Join(socketDir, "user-data.txt")
			writeFile(t, kept, "keep me")
			wd, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			relative, err := filepath.Rel(wd, socketDir)
			if err != nil {
				t.Fatal(err)
			}
			return relative, kept
		}},
		{"name without the prefix", func(t *testing.T) (string, string) {
			dir := t.TempDir()
			kept := filepath.Join(dir, "user-data.txt")
			writeFile(t, kept, "keep me")
			return dir, kept
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newMemoryStateFixture(t)
			second := f.pauseAndEndAgent()
			record, kept := tc.record(t)
			if err := os.Remove(filepath.Join(f.spec.Dir, socketDirFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			if record != "" {
				writeRawSocketRecord(t, f.spec.Dir, record)
			}

			f.requireRestored(second)

			mustExist(t, kept)
		})
	}
}

func TestMemoryStateRestoreFailsOnUnreadableSocketRecord(t *testing.T) {
	t.Parallel()
	f := newMemoryStateFixture(t)
	second := f.pauseAndEndAgent()
	record := filepath.Join(f.spec.Dir, socketDirFile)
	if err := os.Remove(record); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	// A directory in place of the record cannot be read, also not by root.
	if err := os.Mkdir(record, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := second.RestoreFromMemoryState(context.Background(), f.spec, f.stateDir); err == nil ||
		!strings.Contains(err.Error(), record) {
		t.Fatalf("restore = %v, want an error that names %s", err, record)
	}
	mustExist(t, filepath.Join(f.spec.Dir, rootDir))
	mustExist(t, record)
}

// A frozen helper that died cannot be restored, also not by a new helper on
// the same files.
func TestMemoryStateOfDeadHelper(t *testing.T) {
	t.Parallel()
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
