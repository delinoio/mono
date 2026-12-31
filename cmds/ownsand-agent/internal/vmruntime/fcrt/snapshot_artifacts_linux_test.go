// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestJailedSnapshotRoundTrip(t *testing.T) {
	t.Parallel()
	instance := bareRuntime(Options{})
	jail := filepath.Join(t.TempDir(), jailDir)
	if err := os.Mkdir(jail, 0o755); err != nil {
		t.Fatal(err)
	}
	contents := map[string]string{snapState: "devices", snapMemory: "memory"}
	recorder := &recorder{handleAPI: func(writer http.ResponseWriter, request *http.Request, body string) {
		switch request.URL.Path {
		case "/snapshot/create":
			var capture snapshotCreate
			if err := json.Unmarshal([]byte(body), &capture); err != nil || capture.SnapshotPath != snapState || capture.MemFilePath != snapMemory {
				t.Errorf("unexpected capture: %s", body)
			}
			for name, data := range contents {
				if err := os.WriteFile(filepath.Join(jail, name), []byte(data), 0o600); err != nil {
					t.Error(err)
				}
			}
		case "/snapshot/load":
			var load snapshotLoad
			if err := json.Unmarshal([]byte(body), &load); err != nil || load.SnapshotPath != snapState || load.MemBackend.BackendPath != snapMemory || load.VsockOverride == nil || load.VsockOverride.UDSPath != "run/v.sock" {
				t.Errorf("unexpected load: %s", body)
			}
			for name, want := range contents {
				path := filepath.Join(jail, name)
				info, err := os.Stat(path)
				if err != nil || info.Mode().Perm() != 0o444 {
					t.Errorf("restore input %s is not read-only: %v", name, err)
				}
				if data, err := os.ReadFile(path); err != nil || string(data) != want {
					t.Errorf("read %s: %q, %v", name, data, err)
				}
			}
		default:
			t.Errorf("unexpected request %s", request.URL.Path)
		}
		writer.WriteHeader(http.StatusNoContent)
	}}
	api := startFakeVM(t, instance, "fixture", recorder).api
	group := os.Getgid()
	if group == 0 {
		group = firstJailID
	}
	machine := &vm{dir: filepath.Dir(jail), uid: group, api: api}
	dir := t.TempDir()
	if err := machine.captureSnapshot(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	if err := machine.loadSnapshot(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	for name := range contents {
		if _, err := os.Stat(filepath.Join(jail, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("jail retained %s: %v", name, err)
		}
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("snapshot file %s is not private: %v", name, err)
		}
	}
}

// TestSnapshotVerifiesArtifactSet checks that Snapshot requires the artifact
// set of its capture mode and returns an error, with the zero SnapshotInfo,
// when a required file is missing or its size cannot be read.
func TestSnapshotVerifiesArtifactSet(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// memory selects a memory capture (NetworkMode NONE).
		memory bool
		// skipState and skipMemory make the fake Firecracker API omit that
		// file after a successful /snapshot/create reply.
		skipState, skipMemory bool
		// failStat names the artifact whose size read the test makes fail.
		failStat string
		wantErr  string
		wantSize int64
	}{
		{name: "disk only", wantSize: 4},
		{name: "memory", memory: true, wantSize: 4 + 5 + 6},
		{name: "memory state missing", memory: true, skipState: true, wantErr: snapState},
		{name: "memory file missing", memory: true, skipMemory: true, wantErr: snapMemory},
		{name: "disk stat failure", failStat: snapDisk, wantErr: snapDisk},
		{name: "memory stat failure", memory: true, failStat: snapMemory, wantErr: snapMemory},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newFlushCheckedRuntime(t)
			rec := &recorder{handleAPI: func(w http.ResponseWriter, req *http.Request, body string) {
				if req.URL.Path == "/snapshot/create" {
					var capture snapshotCreate
					if err := json.Unmarshal([]byte(body), &capture); err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					for path, data := range map[string]string{capture.SnapshotPath: "state", capture.MemFilePath: "memory"} {
						if (tc.skipState && strings.HasSuffix(path, snapState)) || (tc.skipMemory && strings.HasSuffix(path, snapMemory)) {
							continue
						}
						if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
							t.Error(err)
							w.WriteHeader(http.StatusInternalServerError)
							return
						}
					}
				}
				w.WriteHeader(http.StatusNoContent)
			}}
			v := startFakeVM(t, r, "artifacts", rec)
			v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
			if tc.memory {
				v.network = ownsandv1.NetworkMode_NETWORK_MODE_NONE
			}
			if err := os.WriteFile(filepath.Join(v.dir, diskFile), []byte("disk"), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.failStat != "" {
				errStat := errors.New("injected stat failure")
				r.statArtifact = func(p string) (os.FileInfo, error) {
					if filepath.Base(p) == tc.failStat {
						return nil, errStat
					}
					return os.Stat(p)
				}
			}
			info, err := r.Snapshot(t.Context(), v, filepath.Join(t.TempDir(), "snapshot"))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("snapshot error %v, want one naming %s", err, tc.wantErr)
				}
				// The whole SnapshotInfo is zero: no capture metadata, no macOS
				// hardware model (nil, not empty), and no SourceState or
				// SourceStateUncertain override for the manager to apply.
				if !reflect.DeepEqual(info, vmruntime.SnapshotInfo{}) {
					t.Errorf("failed snapshot returned %+v, want the zero SnapshotInfo", info)
				}
				// The source VM state handling is unchanged: the VM resumes.
				if v.paused {
					t.Error("source VM stayed paused after a failed artifact check")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if info.SizeBytes != tc.wantSize || info.HasMemoryState != tc.memory || !info.FilesSynced {
				t.Errorf("snapshot info = %+v, want size %d, memory %v and flushed files", info, tc.wantSize, tc.memory)
			}
		})
	}
}
