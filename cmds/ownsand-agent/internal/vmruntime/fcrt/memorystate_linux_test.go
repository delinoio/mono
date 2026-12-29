// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// These tests start the test binary as a fake firecracker that boots, saves and
// loads a fake guest over the real API and vsock sockets. They prove the control
// flow of the memory-state pause and not that a real Firecracker restores a
// guest.

const (
	stateHelperEnv = "FCRT_TEST_STATE_HELPER"
	stateLogEnv    = "FCRT_TEST_STATE_LOG"
	// stateFaultEnv names a file that lists the API paths that the fake
	// rejects, one per line; a test changes it between requests.
	stateFaultEnv = "FCRT_TEST_STATE_FAULTS"
	fakeMemory    = "guest memory"
)

type stateGuest struct {
	fakeGuest
	note func(string)
}

func (g *stateGuest) CheckReady(context.Context, *connect.Request[ownsandv1.CheckReadyRequest]) (*connect.Response[ownsandv1.CheckReadyResponse], error) {
	return connect.NewResponse(&ownsandv1.CheckReadyResponse{}), nil
}

func (g *stateGuest) SetClock(context.Context, *connect.Request[ownsandv1.SetClockRequest]) (*connect.Response[ownsandv1.SetClockResponse], error) {
	g.note("guest SetClock")
	return connect.NewResponse(&ownsandv1.SetClockResponse{}), nil
}

func init() {
	if os.Getenv(stateHelperEnv) != "1" {
		return
	}
	note := func(line string) {
		f, err := os.OpenFile(os.Getenv(stateLogEnv), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			os.Exit(3)
		}
		fmt.Fprintln(f, line)
		f.Close()
	}
	sock := os.Args[slices.Index(os.Args, "--api-sock")+1]
	note("launch")
	l, err := net.Listen("unix", sock)
	if err != nil {
		os.Exit(2)
	}
	startGuest := func() error {
		gl, err := net.Listen("unix", vsockSocket)
		if err != nil {
			return err
		}
		mux := http.NewServeMux()
		mux.Handle(ownsandv1connect.NewGuestServiceHandler(&stateGuest{fakeGuest: fakeGuest{rec: &recorder{}}, note: note}))
		var protocols http.Protocols
		protocols.SetUnencryptedHTTP2(true)
		go (&http.Server{Handler: mux, Protocols: &protocols}).Serve(newVsockListener(gl))
		return nil
	}
	live := vmStateRunning
	_ = http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet {
			json.NewEncoder(w).Encode(vmState{State: live})
			return
		}
		var err error
		faults, _ := os.ReadFile(os.Getenv(stateFaultEnv))
		switch what := req.Method + " " + req.URL.Path; what {
		case "PATCH /vm":
			var patch vmState
			err = json.NewDecoder(req.Body).Decode(&patch)
			note(what + " " + string(patch.State))
			if patch.State == vmStateResumed && strings.Contains(string(faults), "resume") {
				err = errors.New("resume rejected")
			} else if live = vmStatePaused; patch.State == vmStateResumed {
				live = vmStateRunning
			}
		case "PUT /snapshot/create":
			note(what)
			var c snapshotCreate
			if err = json.NewDecoder(req.Body).Decode(&c); err == nil {
				err = errors.Join(os.WriteFile(c.MemFilePath, []byte(fakeMemory), 0o600), os.WriteFile(c.SnapshotPath, []byte("devices"), 0o600))
			}
		case "PUT /snapshot/load":
			note(what)
			var c snapshotLoad
			if err = json.NewDecoder(req.Body).Decode(&c); err == nil {
				var mem []byte
				if mem, err = os.ReadFile(c.MemBackend.BackendPath); err == nil && (string(mem) != fakeMemory || !c.ResumeVM || !c.ClockRealtime) {
					err = fmt.Errorf("unexpected load %+v", c)
				}
			}
			if _, serr := os.Stat(filepath.Join(filepath.Dir(c.SnapshotPath), "state.json")); !errors.Is(serr, fs.ErrNotExist) {
				err = errors.New("the state is still marked complete during the load")
			}
			if err == nil && !strings.Contains(string(faults), "/snapshot/load") {
				err = startGuest()
			}
		case "PUT /actions":
			err = startGuest()
		}
		if err == nil && strings.Contains(string(faults), req.URL.Path) {
			err = errors.New("injected fault")
		}
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(apiFault{FaultMessage: err.Error()})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	os.Exit(0)
}

type stateFixture struct {
	t                        *testing.T
	opts                     Options
	spec                     vmruntime.Spec
	stateDir, log, faultFile string
}

func newStateFixture(t *testing.T) *stateFixture {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	f := &stateFixture{t: t, log: filepath.Join(dir, "events.log"), faultFile: filepath.Join(dir, "faults"), stateDir: filepath.Join(dir, "sandboxes", "sbx", "memory-state")}
	t.Setenv(stateHelperEnv, "1")
	t.Setenv(stateLogEnv, f.log)
	t.Setenv(stateFaultEnv, f.faultFile)
	f.opts = Options{Binary: filepath.Join(dir, "firecracker"), Kernel: filepath.Join(dir, "vmlinux"), Rootfs: filepath.Join(dir, "rootfs"),
		VMsDir: filepath.Join(dir, "vms"), MemoryStatePause: true, Logger: quiet()}
	if err := os.Symlink(self, f.opts.Binary); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{f.opts.Kernel: "kernel", f.opts.Rootfs: "guest disk"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.spec = vmruntime.Spec{SandboxID: "sbx", Dir: filepath.Join(f.opts.VMsDir, "sbx"), GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX,
		NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE, Resources: &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 128, DiskGib: 1}}
	return f
}

// runtime returns a new runtime on the same files, like a restarted agent.
func (f *stateFixture) runtime() *Runtime {
	f.t.Helper()
	r, err := newRuntime(f.opts, func() error { return nil })
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { r.Close() })
	return r
}

func (f *stateFixture) create(r *Runtime) vmruntime.VM {
	f.t.Helper()
	v, err := r.Create(context.Background(), f.spec)
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

func (f *stateFixture) fault(what string) {
	f.t.Helper()
	if err := os.WriteFile(f.faultFile, []byte(what), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *stateFixture) count(event string) int {
	b, _ := os.ReadFile(f.log)
	return strings.Count(string(b), event+"\n")
}

func (f *stateFixture) requireComplete(r *Runtime, want bool) {
	f.t.Helper()
	if _, err := r.CheckSavedState(f.stateDir); (err == nil) != want {
		f.t.Fatalf("complete saved check error = %v, want complete %v", err, want)
	}
}

func TestMemoryStatePauseAndRestore(t *testing.T) {
	f := newStateFixture(t)
	r := f.runtime()
	v := f.create(r)
	info, err := r.PauseToMemoryState(context.Background(), v, f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if !v.(*vm).hasExited() {
		t.Fatal("the pause left the process running")
	}
	if size, err := r.CheckSavedState(f.stateDir); err != nil || size != info.SizeBytes || size != int64(len(fakeMemory)+len("devices")) {
		t.Fatalf("saved state = %d, %v (%+v)", size, err, info)
	}
	if ids, err := r.Running(context.Background()); err != nil || len(ids) != 0 {
		t.Fatalf("running = %v, %v", ids, err)
	}
	snap := filepath.Join(t.TempDir(), "snapshot")
	if info, err := r.SnapshotFromSavedState(context.Background(), f.spec, f.stateDir, snap); err != nil || !info.HasMemoryState {
		t.Fatalf("snapshot = %+v, %v", info, err)
	}
	if b, err := readDiskHead(filepath.Join(snap, snapDisk)); err != nil || !strings.HasPrefix(string(b), "guest disk") {
		t.Fatalf("snapshot disk = %q, %v", b, err)
	}

	// The agent restarts: the state and the disk stay for the next process.
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = f.runtime()
	f.requireComplete(r, true)
	restored, err := r.RestoreFromMemoryState(context.Background(), f.spec, f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if restored.RestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE {
		t.Fatalf("restore path = %v", restored.RestorePath())
	}
	if n, loads, clocks := f.count("launch"), f.count("PUT /snapshot/load"), f.count("guest SetClock"); n != 2 || loads != 1 || clocks != 1 {
		t.Fatalf("launches = %d, loads = %d, clock updates = %d", n, loads, clocks)
	}
	if _, err := os.Stat(f.stateDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("state after the restore: %v", err)
	}
	// The restored microVM pauses and deletes like any other.
	if _, err := r.PauseToMemoryState(context.Background(), restored, f.stateDir); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(context.Background(), f.spec.SandboxID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.spec.Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("VM directory after the delete: %v", err)
	}
}

func TestMemoryStatePauseFailures(t *testing.T) {
	f := newStateFixture(t)
	r := f.runtime()
	v := f.create(r)
	f.fault("/snapshot/create")
	if _, err := r.PauseToMemoryState(context.Background(), v, f.stateDir); err == nil || errors.Is(err, vmruntime.ErrStateUncertain) {
		t.Fatalf("failed save = %v", err)
	}
	f.requireComplete(r, false)
	if v.(*vm).hasExited() || f.count("PATCH /vm Resumed") != 1 {
		t.Fatal("the microVM does not run after the failed save")
	}

	// The save and the resume fail: the state of the microVM is unknown.
	f.fault("/snapshot/create resume")
	if _, err := r.PauseToMemoryState(context.Background(), v, f.stateDir); !errors.Is(err, vmruntime.ErrStateUncertain) {
		t.Fatalf("failed save and resume = %v", err)
	}
	// A repeated pause settles it.
	f.fault("")
	if _, err := r.PauseToMemoryState(context.Background(), v, f.stateDir); err != nil {
		t.Fatal(err)
	}
	f.requireComplete(r, true)
}

// A process that survives the kill leaves an incomplete state, and a repeated
// pause completes it.
func TestMemoryStatePauseRepeatsAnUnconfirmedStop(t *testing.T) {
	f := newStateFixture(t)
	r := f.runtime()
	v := f.create(r)
	signalGroup := r.signalGroup
	r.signalGroup, r.stopTimeout = func(int) error { return nil }, 50*time.Millisecond
	if _, err := r.PauseToMemoryState(context.Background(), v, f.stateDir); !errors.Is(err, vmruntime.ErrStateUncertain) {
		t.Fatalf("pause = %v, want an uncertain state", err)
	}
	f.requireComplete(r, false)
	r.signalGroup, r.stopTimeout = signalGroup, exitTimeout
	if _, err := r.PauseToMemoryState(context.Background(), v, t.TempDir()); err == nil {
		t.Fatal("the saved state moved to another directory")
	}
	if _, err := r.PauseToMemoryState(context.Background(), v, f.stateDir); err != nil {
		t.Fatal(err)
	}
	f.requireComplete(r, true)
	if n := f.count("PUT /snapshot/create"); n != 1 {
		t.Fatalf("saves = %d, want 1", n)
	}
}

// A failed completion after the exit of the process keeps the state, and a
// repeated pause only completes it.
func TestMemoryStatePauseRepeatsAFailedCompletion(t *testing.T) {
	f := newStateFixture(t)
	r := f.runtime()
	v := f.create(r)
	record := filepath.Join(f.stateDir, "state.json")
	signalGroup := r.signalGroup
	r.signalGroup = func(pid int) error {
		// A directory in place of the record makes the rename fail.
		return errors.Join(os.MkdirAll(filepath.Join(record, "block"), 0o700), signalGroup(pid))
	}
	if _, err := r.PauseToMemoryState(context.Background(), v, f.stateDir); !errors.Is(err, vmruntime.ErrSaveUnfinished) {
		t.Fatalf("failed completion = %v, want ErrSaveUnfinished", err)
	}
	if !v.(*vm).hasExited() {
		t.Fatal("the process did not end before the completion")
	}
	f.requireComplete(r, false)
	if err := os.RemoveAll(record); err != nil {
		t.Fatal(err)
	}
	if _, err := r.PauseToMemoryState(context.Background(), v, f.stateDir); err != nil {
		t.Fatal(err)
	}
	f.requireComplete(r, true)
	if n := f.count("PUT /snapshot/create"); n != 1 {
		t.Fatalf("saves = %d, want 1", n)
	}
}

func TestMemoryStateRestoreFailureNeverBootsCold(t *testing.T) {
	f := newStateFixture(t)
	r := f.runtime()
	if _, err := r.PauseToMemoryState(context.Background(), f.create(r), f.stateDir); err != nil {
		t.Fatal(err)
	}
	// A canceled restore and a spec of another size do not use the state.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.RestoreFromMemoryState(canceled, f.spec, f.stateDir); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled restore = %v", err)
	}
	other := f.spec
	other.Resources = &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 128, DiskGib: 1}
	if _, err := r.RestoreFromMemoryState(context.Background(), other, f.stateDir); err == nil {
		t.Fatal("the state was restored into a VM of another size")
	}
	f.requireComplete(r, true)

	f.fault("/snapshot/load")
	boots := f.count("PUT /actions")
	if _, err := r.RestoreFromMemoryState(context.Background(), f.spec, f.stateDir); err == nil {
		t.Fatal("the restore succeeded")
	}
	f.requireComplete(r, false)
	if f.count("PUT /actions") != boots {
		t.Fatal("the failed restore booted the disk cold")
	}
	if ids, err := r.Running(context.Background()); err != nil || len(ids) != 0 {
		t.Fatalf("running after the failed restore = %v, %v", ids, err)
	}
	if _, err := os.Stat(filepath.Join(f.spec.Dir, diskFile)); err != nil {
		t.Fatalf("disk after the failed restore: %v", err)
	}
	f.fault("")
	if _, err := r.RestoreFromMemoryState(context.Background(), f.spec, f.stateDir); !errors.Is(err, vmruntime.ErrIncompleteSavedState) {
		t.Fatalf("second restore = %v", err)
	}
}

func TestMemoryStateRestoreJailCopyFailure(t *testing.T) {
	for _, name := range []string{"source read", "destination write", "source shrank", "marker removed", "unconfirmed stop"} {
		t.Run(name, func(t *testing.T) {
			f := newStateFixture(t)
			r := f.runtime()
			if _, err := r.PauseToMemoryState(t.Context(), f.create(r), f.stateDir); err != nil {
				t.Fatal(err)
			}
			dir, err := os.Open(f.spec.Dir)
			if err != nil {
				t.Fatal(err)
			}
			defer dir.Close()
			v := &vm{id: f.spec.SandboxID, dir: f.spec.Dir, dirFile: dir}
			if err := r.register(v); err != nil {
				t.Fatal(err)
			}
			if err := r.startProcess(t.Context(), v); err != nil {
				t.Fatal(err)
			}
			// Use the fake process without a chroot and inject the failure at
			// the jail staging boundary before it receives a snapshot load.
			v.uid = firstJailID
			source := filepath.Join(f.stateDir, snapMemory)
			var copyErr error = &os.PathError{Op: "read", Path: source, Err: unix.EIO}
			wantRetry := name == "source read"
			switch name {
			case "destination write":
				copyErr = &os.PathError{Op: "write", Path: filepath.Join(v.dir, jailDir, snapMemory), Err: unix.EIO}
			case "source shrank":
				copyErr = errDiskShrank
			case "unconfirmed stop":
				signal, timeout := r.signalGroup, r.stopTimeout
				r.signalGroup = func(int) error { return unix.EPERM }
				r.stopTimeout = time.Millisecond
				t.Cleanup(func() { r.signalGroup, r.stopTimeout = signal, timeout })
			}
			loadErr := v.loadSnapshot(t.Context(), v.api, f.stateDir, true, func(_ context.Context, path, _ string, _ os.FileMode) error {
				if path == source {
					if name == "marker removed" {
						if err := vmruntime.InvalidateSavedState(f.stateDir); err != nil {
							t.Fatal(err)
						}
					}
					return copyErr
				}
				return nil
			})
			err = r.finishFailedMemoryRestore(v, f.stateDir, loadErr)
			if errors.Is(err, vmruntime.ErrUnreadableSavedState) != wantRetry || !errors.Is(err, copyErr) {
				t.Fatalf("restore = %v, want staged error %v, retryable = %v", err, copyErr, wantRetry)
			}
			if f.count("PUT /snapshot/load") != 0 || v.hasExited() == (name == "unconfirmed stop") {
				t.Fatalf("failed staging sent %d loads, process exited = %v", f.count("PUT /snapshot/load"), v.hasExited())
			}
			f.requireComplete(r, name != "marker removed")
			if _, err := os.Stat(filepath.Join(f.spec.Dir, diskFile)); err != nil {
				t.Fatal(err)
			}
			if wantRetry {
				if _, err := r.RestoreFromMemoryState(t.Context(), f.spec, f.stateDir); err != nil {
					t.Fatalf("retry after source failure = %v", err)
				}
			}
		})
	}
}

// The removal of the completion marker is flushed before the snapshot load
// resumes the guest, and a failed flush stops the restore before the load.
func TestMemoryStateRestoreFlushesTheRemovalBeforeTheLoad(t *testing.T) {
	errFlush := errors.New("flush failed")
	for _, tc := range []struct {
		name  string
		err   error
		loads int
	}{{"flushed", nil, 1}, {"failed flush", errFlush, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStateFixture(t)
			r := f.runtime()
			if _, err := r.PauseToMemoryState(context.Background(), f.create(r), f.stateDir); err != nil {
				t.Fatal(err)
			}
			flushes := 0
			t.Cleanup(store.SetSyncDirForTest(func(path string) error {
				if path != f.stateDir {
					return nil
				}
				flushes++
				if n := f.count("PUT /snapshot/load"); n != 0 {
					t.Errorf("snapshot loads before the flush = %d", n)
				}
				if _, err := os.Lstat(filepath.Join(path, "state.json")); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("completion marker at the flush: %v, want it removed", err)
				}
				return tc.err
			}))
			if _, err := r.RestoreFromMemoryState(context.Background(), f.spec, f.stateDir); !errors.Is(err, tc.err) {
				t.Fatalf("restore = %v, want %v", err, tc.err)
			}
			if loads := f.count("PUT /snapshot/load"); flushes != 1 || loads != tc.loads {
				t.Fatalf("flushes = %d, loads = %d, want 1 and %d", flushes, loads, tc.loads)
			}
		})
	}
}

func TestMemoryStatePauseIsOptional(t *testing.T) {
	f := newStateFixture(t)
	f.opts.MemoryStatePause = false
	r := f.runtime()
	v := f.create(r)
	if _, err := r.PauseToMemoryState(context.Background(), v, f.stateDir); !errors.Is(err, vmruntime.ErrUnsupported) {
		t.Fatalf("pause = %v", err)
	}
	if v.(*vm).hasExited() || f.count("PATCH /vm Paused") != 0 {
		t.Fatal("an unsupported pause touched the microVM")
	}
	for _, c := range r.Capabilities(context.Background()).Checks {
		if c.GetCheckId() == vmruntime.CheckMemoryStatePause {
			t.Fatalf("the disabled pause is reported: %v", c)
		}
	}
}

// The network links of paused sandboxes are reserved before the first create of
// a new agent process.
func TestHoldSavedLinks(t *testing.T) {
	vms := t.TempDir()
	for name, content := range map[string]string{"paused": "1", "damaged": "x", "running": ""} {
		if err := os.MkdirAll(filepath.Join(vms, name), 0o700); err != nil {
			t.Fatal(err)
		}
		if content != "" {
			if err := os.WriteFile(filepath.Join(vms, name, linkFile), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	network := netpolicy.NewManager(quiet())
	holdSavedLinks(network, vms, quiet())
	if err := network.HoldLink("other", 1); err == nil {
		t.Fatal("the link of a paused sandbox is free")
	}
	if err := network.HoldLink("other", 2); err != nil {
		t.Fatal(err)
	}
	holdSavedLinks(network, filepath.Join(vms, "absent"), quiet())
}
