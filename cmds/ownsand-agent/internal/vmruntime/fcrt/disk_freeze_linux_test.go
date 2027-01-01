// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestOutboundDiskSnapshotBlocksWritesThroughPause(t *testing.T) {
	t.Parallel()
	for _, explicit := range []bool{true, false} {
		name := "temporary pause"
		if explicit {
			name = "explicit pause"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newFlushCheckedRuntime(t)
			freeze := newSyncGate()
			defer freeze.open()
			pause := newSyncGate()
			defer pause.open()
			thawed := make(chan struct{})
			rec := &recorder{
				freeze: func(ctx context.Context) error { freeze.hold(ctx); return nil },
				thaw:   func() error { close(thawed); return nil },
				handleAPI: func(w http.ResponseWriter, req *http.Request, body string) {
					if strings.Contains(body, `"Paused"`) {
						pause.hold(req.Context())
					}
					w.WriteHeader(http.StatusNoContent)
				},
			}
			v := startFakeVM(t, r, "outbound-boundary", rec)
			v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
			disk := filepath.Join(v.dir, diskFile)
			if err := os.WriteFile(disk, []byte("before"), 0o600); err != nil {
				t.Fatal(err)
			}
			snapshotDir := filepath.Join(t.TempDir(), "snapshot")
			capture := func() error {
				_, err := r.Snapshot(t.Context(), v, snapshotDir)
				return err
			}
			done := make(chan error, 1)
			go func() {
				if explicit {
					done <- r.Pause(t.Context(), v)
				} else {
					done <- capture()
				}
			}()
			freeze.awaitReceived(t)
			// Model a write that reaches the guest once freezing has started.
			// The guest allows it to modify the backing disk only after thaw.
			writeStarted := make(chan struct{})
			writeDone := make(chan error, 1)
			go func() {
				close(writeStarted)
				select {
				case <-thawed:
					writeDone <- os.WriteFile(disk, []byte("after"), 0o600)
				case <-t.Context().Done():
				}
			}()
			<-writeStarted
			freeze.open()
			pause.awaitReceived(t)
			select {
			case <-thawed:
				t.Fatal("guest writes were released before vCPUs paused")
			default:
			}
			pause.open()
			if err := awaitDone(t, done); err != nil {
				t.Fatal(err)
			}
			if explicit {
				if err := capture(); err != nil {
					t.Fatal(err)
				}
				if got, want := rec.list(), []string{"exec sync", "freeze disk", `api PATCH /vm {"state":"Paused"}`}; !slices.Equal(got, want) {
					t.Fatalf("capture of paused guest changed its state: %q", got)
				}
				if err := r.Resume(t.Context(), v); err != nil {
					t.Fatal(err)
				}
			}
			if err := awaitDone(t, writeDone); err != nil {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(filepath.Join(snapshotDir, snapDisk)); err != nil || string(data) != "before" {
				t.Fatalf("snapshot disk = %q, %v", data, err)
			}
			if data, err := os.ReadFile(disk); err != nil || string(data) != "after" {
				t.Fatalf("source disk after resume = %q, %v", data, err)
			}
		})
	}
}

func TestOutboundDiskSnapshotRollsBackFreeze(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, phase string
		want        error
		events      []string
	}{
		{"freeze fails", "freeze", vmruntime.ErrSnapshotBoundary, []string{"freeze disk", "thaw disk"}},
		{"pause rejected", "pause", nil, []string{"freeze disk", `api PATCH /vm {"state":"Paused"}`, "thaw disk"}},
		{"pause reply lost", "lost-pause", io.EOF, []string{"freeze disk", `api PATCH /vm {"state":"Paused"}`, "api GET / ", `api PATCH /vm {"state":"Resumed"}`, "thaw disk"}},
		{"canceled during freeze", "cancel-freeze", context.Canceled, []string{"freeze disk", "thaw disk"}},
		{"canceled during pause", "cancel-pause", context.Canceled, []string{"freeze disk", `api PATCH /vm {"state":"Paused"}`, `api PATCH /vm {"state":"Resumed"}`, "thaw disk"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			rec := &recorder{
				freeze: func(context.Context) error {
					switch tc.phase {
					case "freeze":
						return errors.New("injected freeze error")
					case "cancel-freeze":
						cancel()
					}
					return nil
				},
				handleAPI: func(w http.ResponseWriter, req *http.Request, body string) {
					if tc.phase == "lost-pause" && req.Method == http.MethodGet {
						_, _ = w.Write([]byte(`{"state":"Paused"}`))
						return
					}
					if strings.Contains(body, `"Paused"`) {
						switch tc.phase {
						case "pause":
							http.Error(w, `{"fault_message":"pause rejected"}`, http.StatusBadRequest)
							return
						case "lost-pause":
							dropAPIReply(t, w)
							return
						case "cancel-pause":
							cancel()
						}
					}
					w.WriteHeader(http.StatusNoContent)
				},
			}
			r := newFlushCheckedRuntime(t)
			v := startFakeVM(t, r, "failure", rec)
			v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
			dir := filepath.Join(t.TempDir(), "snapshot")
			info, err := r.Snapshot(ctx, v, dir)
			if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) || !reflect.DeepEqual(info, vmruntime.SnapshotInfo{}) {
				t.Fatalf("snapshot = %+v, %v, want no capture and %v", info, err, tc.want)
			}
			if _, err := os.Stat(filepath.Join(dir, snapDisk)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("disk artifact exists after a failed pause: %v", err)
			}
			want := append([]string{"exec sync"}, tc.events...)
			if v.diskFreeze.pending || v.paused || !slices.Equal(rec.list(), want) {
				t.Fatalf("rollback left paused=%v, freeze=%+v, events=%q", v.paused, v.diskFreeze, rec.list())
			}
		})
	}
}

func TestOutboundSnapshotThawFailureFencesSource(t *testing.T) {
	t.Parallel()
	attempts := 0
	rec := &recorder{thaw: func() error {
		attempts++
		if attempts == 1 {
			return errors.New("injected thaw error")
		}
		return nil
	}}
	r := newFlushCheckedRuntime(t)
	v := startFakeVM(t, r, "thaw-failure", rec)
	v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	if err := os.WriteFile(filepath.Join(v.dir, diskFile), []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := r.Snapshot(t.Context(), v, filepath.Join(t.TempDir(), "snapshot"))
	if !errors.Is(err, vmruntime.ErrStateUncertain) || !reflect.DeepEqual(info, vmruntime.SnapshotInfo{SourceStateUncertain: true}) {
		t.Fatalf("snapshot after failed thaw = %+v, %v", info, err)
	}
	if v.diskFreeze.held || !v.diskFreeze.pending {
		t.Fatalf("expected an unconfirmed thaw: %+v", v.diskFreeze)
	}
	if err := r.Resume(t.Context(), v); err != nil || v.diskFreeze.pending {
		t.Fatalf("resume retry = %v, freeze = %+v", err, v.diskFreeze)
	}
}

func TestOutboundLegacyGuestStillPausesAndResumes(t *testing.T) {
	t.Parallel()
	r := newFlushCheckedRuntime(t)
	rec := &recorder{diskUnavailable: true}
	v := startFakeVM(t, r, "legacy", rec)
	v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	if err := r.Pause(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Snapshot(t.Context(), v, filepath.Join(t.TempDir(), "snapshot")); !errors.Is(err, vmruntime.ErrSnapshotBoundary) {
		t.Fatalf("snapshot of paused legacy guest = %v", err)
	}
	if err := r.Resume(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	if got, want := rec.list(), []string{"exec sync", `api PATCH /vm {"state":"Paused"}`, `api PATCH /vm {"state":"Resumed"}`}; !slices.Equal(got, want) {
		t.Fatalf("legacy guest events = %q, want %q", got, want)
	}
}

func TestOutboundExplicitPauseAfterFreezeFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		thawErr error
	}{
		{name: "confirmed thaw"},
		{name: "unconfirmed thaw", thawErr: errors.New("injected thaw error")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newFlushCheckedRuntime(t)
			rec := &recorder{
				freeze: func(context.Context) error { return errors.New("injected freeze error") },
				thaw:   func() error { return tc.thawErr },
			}
			v := startFakeVM(t, r, "freeze-failure", rec)
			v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
			err := r.Pause(t.Context(), v)
			want := []string{"exec sync", "freeze disk", "thaw disk"}
			if tc.thawErr == nil {
				if err != nil || !v.paused || v.diskFreeze.held || v.diskFreeze.pending {
					t.Fatalf("pause = %v, paused = %v, freeze = %+v", err, v.paused, v.diskFreeze)
				}
				if _, err := r.Snapshot(t.Context(), v, filepath.Join(t.TempDir(), "snapshot")); !errors.Is(err, vmruntime.ErrSnapshotBoundary) {
					t.Fatalf("snapshot after pause without a boundary = %v", err)
				}
				want = append(want, `api PATCH /vm {"state":"Paused"}`)
			} else if !errors.Is(err, vmruntime.ErrStateUncertain) || v.paused || !v.diskFreeze.pending {
				t.Fatalf("pause = %v, paused = %v, freeze = %+v", err, v.paused, v.diskFreeze)
			}
			if got := rec.list(); !slices.Equal(got, want) {
				t.Fatalf("pause events = %q, want %q", got, want)
			}
		})
	}
}

func TestCanceledOutboundPauseResumesAndThaws(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rec := &recorder{handleAPI: func(w http.ResponseWriter, req *http.Request, body string) {
		if req.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"state":"Paused"}`))
			return
		}
		if strings.Contains(body, `"Paused"`) {
			cancel()
		}
		w.WriteHeader(http.StatusNoContent)
	}}
	r := newFlushCheckedRuntime(t)
	v := startFakeVM(t, r, "canceled-pause", rec)
	v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	if err := r.Pause(ctx, v); !errors.Is(err, context.Canceled) || v.paused || v.diskFreeze.pending {
		t.Fatalf("pause = %v, paused = %v, freeze = %+v", err, v.paused, v.diskFreeze)
	}
	want := []string{"exec sync", "freeze disk", `api PATCH /vm {"state":"Paused"}`, "api GET / ", `api PATCH /vm {"state":"Resumed"}`, "thaw disk"}
	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("rollback events = %q, want %q", got, want)
	}
}

func TestRestoredGuestWaitsForDiskThaw(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		cancel bool
	}{
		{name: "retry before readiness"},
		{name: "canceled before thaw", cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newFlushCheckedRuntime(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var attempts atomic.Int32
			rec := &recorder{ready: true, thaw: func() error {
				if attempts.Add(1) == 1 {
					return errors.New("first thaw failed")
				}
				if tc.cancel {
					cancel()
					return errors.New("thaw failed again")
				}
				return nil
			}}
			v := startFakeVM(t, r, "restore-thaw", rec)
			v.diskFreeze = diskFreeze{generation: 1, pending: true, held: true}
			err := r.waitRestoredGuest(ctx, v)
			want := []string{"thaw disk", "thaw disk"}
			if tc.cancel {
				if !errors.Is(err, context.Canceled) || !errors.Is(err, vmruntime.ErrStateUncertain) || !v.diskFreeze.pending {
					t.Fatalf("readiness after failed thaw = %v, freeze = %+v", err, v.diskFreeze)
				}
			} else {
				if err != nil || v.diskFreeze.pending {
					t.Fatalf("readiness after thaw retry = %v, freeze = %+v", err, v.diskFreeze)
				}
				want = append(want, "guest ready")
			}
			if got := rec.list(); !slices.Equal(got, want) {
				t.Fatalf("restore events = %q, want %q", got, want)
			}
		})
	}
}

func TestOutboundSavedStateSnapshotRequiresRecordedFreeze(t *testing.T) {
	t.Parallel()
	r := newFlushCheckedRuntime(t)
	dir := t.TempDir()
	state, dst := t.TempDir(), filepath.Join(t.TempDir(), "snapshot")
	spec := vmruntime.Spec{SandboxID: "saved", Dir: dir, GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX,
		NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND, Resources: &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 128}}
	for _, file := range []string{filepath.Join(dir, diskFile), filepath.Join(state, snapState), filepath.Join(state, snapMemory)} {
		if err := os.WriteFile(file, []byte("before"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stage := func(names ...string) {
		t.Helper()
		if _, err := vmruntime.StageSavedState(state, vmruntime.NewSavedState(spec), names...); err != nil {
			t.Fatal(err)
		}
		if err := vmruntime.CompleteSavedState(state); err != nil {
			t.Fatal(err)
		}
	}
	if err := (diskFreeze{generation: 2, pending: true, held: true}).save(state); err != nil {
		t.Fatal(err)
	}
	stage(snapState, snapMemory)
	if _, err := r.SnapshotFromSavedState(t.Context(), spec, state, dst); !errors.Is(err, vmruntime.ErrSnapshotBoundary) {
		t.Fatalf("capture with an unrecorded freeze = %v", err)
	}
	stage(snapState, snapMemory, diskFreezeFile)
	if info, err := r.SnapshotFromSavedState(t.Context(), spec, state, dst); err != nil || info.HasMemoryState || info.SizeBytes != 6 {
		t.Fatalf("capture with a recorded freeze = %+v, %v", info, err)
	}
}
