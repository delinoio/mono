// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const (
	snapshotTestMemoryMiB = 8192
	// Leave time for the pause and resume HTTP calls under parallel load.
	// The capture must still outlast the default timeout by a factor of four.
	snapshotTestBaseTimeout = 500 * time.Millisecond
	snapshotTestDelay       = 4 * snapshotTestBaseTimeout
)

func TestLiveSnapshotSurvivesDefaultAPITimeout(t *testing.T) {
	t.Parallel()
	r := newFlushCheckedRuntime(t)
	dir := t.TempDir()
	rec := &recorder{handleAPI: func(w http.ResponseWriter, req *http.Request, _ string) {
		if req.URL.Path == "/snapshot/create" {
			select {
			case <-req.Context().Done():
				return
			case <-time.After(snapshotTestDelay):
			}
			for _, name := range []string{snapState, snapMemory} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}}
	v := startFakeVM(t, r, "slow-capture", rec)
	v.network = ownsandv1.NetworkMode_NETWORK_MODE_NONE
	v.memMiB = snapshotTestMemoryMiB
	v.api.hc.Timeout = snapshotTestBaseTimeout
	if err := os.WriteFile(filepath.Join(v.dir, diskFile), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}

	info, err := r.Snapshot(t.Context(), v, dir)
	if err != nil || !info.HasMemoryState {
		t.Fatalf("Snapshot() = %+v, %v; want a memory snapshot", info, err)
	}
	if events := rec.list(); !slices.Contains(events, `api PATCH /vm {"state":"Resumed"}`) {
		t.Fatalf("Snapshot() did not resume the source: %q", events)
	}
}

func TestSnapshotMemoryRequestsUseScaledDeadline(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	scaledTimeout := savedStateTimeout(snapshotTestMemoryMiB)
	synctest.Test(t, func(t *testing.T) {
		v := &vm{memMiB: snapshotTestMemoryMiB}
		v.api = &apiClient{hc: &http.Client{
			Timeout: snapshotTestBaseTimeout,
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				deadline, ok := req.Context().Deadline()
				if !ok || time.Until(deadline) != scaledTimeout {
					t.Errorf("%s timeout = %v, want %v", req.URL.Path, time.Until(deadline), scaledTimeout)
				}
				if req.URL.Path == "/snapshot/create" {
					<-req.Context().Done()
					return nil, req.Context().Err()
				}
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-time.After(snapshotTestDelay):
					return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
				}
			}),
		}}
		if err := v.loadSnapshot(t.Context(), dir, false); err != nil {
			t.Errorf("loadSnapshot() = %v; want success", err)
		}
		started := time.Now()
		if err := v.captureSnapshot(t.Context(), dir, true); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("captureSnapshot() = %v; want deadline exceeded", err)
		}
		if elapsed := time.Since(started); elapsed != scaledTimeout {
			t.Errorf("captureSnapshot() stopped after %v; want %v", elapsed, scaledTimeout)
		}
	})
}
