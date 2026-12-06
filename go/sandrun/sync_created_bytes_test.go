// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// tempListRecorder records the bytes that the guest acknowledged for each
// temporary sync upload, keyed by the file name suffix (".tar", ".inspect",
// ".delete"). The sync cleans the files up, so the recorder is the only
// witness of the sizes.
type tempListRecorder struct {
	sandrunv1connect.DevSessionServiceClient
	acknowledged map[string]int64
}

func (r *tempListRecorder) WriteDevSessionFile(ctx context.Context, req *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
	res, err := r.DevSessionServiceClient.WriteDevSessionFile(ctx, req)
	if err == nil {
		path := req.Msg.GetPath()
		if i := strings.LastIndexByte(path, '.'); i >= 0 && strings.Contains(path, ".sandrun-sync-") {
			r.acknowledged[path[i:]] = res.Msg.GetOffset() + res.Msg.GetLength()
		}
	}
	return res, err
}

// recordTempLists wraps the fixture client so that it records acknowledged
// temporary uploads, and resets the record on each call.
func (f *createdFixture) recordTempLists() *tempListRecorder {
	r := &tempListRecorder{DevSessionServiceClient: f.c.devSessions, acknowledged: map[string]int64{}}
	f.c.devSessions = r
	return r
}

// syncWithProgress runs a sync and returns the result and its progress events.
func (f *createdFixture) syncWithProgress(t *testing.T) (*SyncResult, []TransferProgress) {
	t.Helper()
	var got []TransferProgress
	params := f.params
	params.Progress = func(p TransferProgress) { got = append(got, p) }
	res, err := f.c.Sync(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	return res, got
}

func requireFinalProgress(t *testing.T, got []TransferProgress, sent int64, applying bool) {
	t.Helper()
	var phases []TransferProgress
	for _, p := range got {
		if p.Phase == TransferApplying || p.Phase == TransferDone {
			phases = append(phases, p)
		}
	}
	want := []TransferProgress{{Phase: TransferDone, BytesDone: sent, BytesTotal: sent}}
	if applying {
		want = slices.Insert(want, 0, TransferProgress{Phase: TransferApplying, BytesDone: sent, BytesTotal: sent})
	}
	if !slices.Equal(phases, want) {
		t.Fatalf("applying and done progress = %+v, want %+v", phases, want)
	}
}

func TestSyncCountsInspectListUploads(t *testing.T) { //nolint:paralleltest // Not parallel: the fixture sets environment variables.
	t.Run("new file existence check", func(t *testing.T) {
		f := newCreatedFixture(t)
		rec := f.recordTempLists()
		f.setLocal(t, createdNew, "fresh")
		res, got := f.syncWithProgress(t)
		archive, inspect := rec.acknowledged[".tar"], rec.acknowledged[".inspect"]
		if archive == 0 || inspect == 0 {
			t.Fatalf("acknowledged = %v, want an archive and an inspect list", rec.acknowledged)
		}
		if res.Uploaded != 1 || res.BytesSent != archive+inspect {
			t.Fatalf("sync = %+v, want BytesSent = %d archive + %d inspect", res, archive, inspect)
		}
		requireFinalProgress(t, got, archive+inspect, true)
	})

	t.Run("hash check and deletion list on retry", func(t *testing.T) {
		f := newCreatedFixture(t)
		f.failCreatedSync(t)
		f.c = f.freshClient(t)
		rec := f.recordTempLists()
		res, got := f.syncWithProgress(t)
		inspect, deletes := rec.acknowledged[".inspect"], rec.acknowledged[".delete"]
		if inspect == 0 || deletes == 0 {
			t.Fatalf("acknowledged = %v, want an inspect list and a deletion list", rec.acknowledged)
		}
		if res.Deleted != 1 || res.BytesSent != inspect+deletes {
			t.Fatalf("retry = %+v, want BytesSent = %d inspect + %d delete", res, inspect, deletes)
		}
		requireFinalProgress(t, got, inspect+deletes, true)
		f.requireGuestAbsent(t, createdNew)
	})

	t.Run("hash check of an empty plan", func(t *testing.T) {
		f := newCreatedFixture(t)
		f.failCreatedSync(t)
		// The guest lost the file, so the retry resolves the entry and has
		// nothing to apply. The inspect list is the only upload.
		if err := os.Remove(filepath.Join(f.ws, createdNew)); err != nil {
			t.Fatal(err)
		}
		f.c = f.freshClient(t)
		rec := f.recordTempLists()
		res, got := f.syncWithProgress(t)
		inspect := rec.acknowledged[".inspect"]
		if inspect == 0 || len(rec.acknowledged) != 1 {
			t.Fatalf("acknowledged = %v, want only an inspect list", rec.acknowledged)
		}
		if res.Uploaded != 0 || res.Deleted != 0 || res.BytesSent != inspect {
			t.Fatalf("retry = %+v, want BytesSent = %d inspect", res, inspect)
		}
		requireFinalProgress(t, got, inspect, false)
	})

	t.Run("unchanged sync sends nothing", func(t *testing.T) {
		f := newCreatedFixture(t)
		rec := f.recordTempLists()
		res, got := f.syncWithProgress(t)
		if res.BytesSent != 0 || len(rec.acknowledged) != 0 {
			t.Fatalf("unchanged sync = %+v, acknowledged = %v", res, rec.acknowledged)
		}
		requireFinalProgress(t, got, 0, false)
	})
}
