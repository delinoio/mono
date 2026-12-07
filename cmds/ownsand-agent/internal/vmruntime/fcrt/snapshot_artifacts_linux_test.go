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
			if info.SizeBytes != tc.wantSize || info.HasMemoryState != tc.memory {
				t.Errorf("snapshot info = %+v, want size %d and memory %v", info, tc.wantSize, tc.memory)
			}
		})
	}
}
