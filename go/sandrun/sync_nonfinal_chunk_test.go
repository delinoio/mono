// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// chunkFailTransport answers the writes of path that fail matches with a
// server status, and passes every other request through.
type chunkFailTransport struct {
	base   http.RoundTripper
	path   string
	fail   func(*sandrunv1.WriteDevSessionFileRequest) bool
	status string // the Connect code of the injected error
	failed atomic.Int64
}

func (tr *chunkFailTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path != writeProc {
		return tr.base.RoundTrip(r)
	}
	body, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if err != nil {
		return nil, err
	}
	var req sandrunv1.WriteDevSessionFileRequest
	if proto.Unmarshal(body, &req) == nil && req.GetPath() == tr.path && tr.fail(&req) {
		tr.failed.Add(1)
		return &http.Response{
			StatusCode: http.StatusInternalServerError, Proto: "HTTP/2.0", ProtoMajor: 2,
			Header:  http.Header{"Content-Type": {"application/json"}},
			Body:    io.NopCloser(strings.NewReader(`{"code":"` + tr.status + `","message":"injected"}`)),
			Request: r,
		}, nil
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return tr.base.RoundTrip(r)
}

// failingClient returns a client like c that fails the matching writes of path.
func failingClient(t *testing.T, c *Client, baseURL, key, path, status string, fail func(*sandrunv1.WriteDevSessionFileRequest) bool) (*Client, *chunkFailTransport) {
	t.Helper()
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	base := &http.Transport{Protocols: protocols}
	t.Cleanup(base.CloseIdleConnections)
	tr := &chunkFailTransport{base: base, path: path, status: status, fail: fail}
	out, err := New(Options{BaseURL: baseURL, APIKey: key, HTTPClient: &http.Client{Transport: tr}})
	if err != nil {
		t.Fatal(err)
	}
	out.timing = c.timing
	return out, tr
}

func firstNonFinalChunk(req *sandrunv1.WriteDevSessionFileRequest) bool {
	return req.GetOffset() == 0 && !req.GetFinal()
}

func finalChunk(req *sandrunv1.WriteDevSessionFileRequest) bool { return req.GetFinal() }

// Long paths make the manifest, the pending update list and the created-file
// record of largeRecordFiles files each larger than one chunk.
const largeRecordFiles = 1800

func writeLargeRecordFiles(t *testing.T, root, contents string) {
	t.Helper()
	segment := strings.Repeat("d", 180)
	dir := filepath.Join(root, segment, segment, segment)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range largeRecordFiles {
		name := fmt.Sprintf("%s-%04d", strings.Repeat("f", 90), i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSyncReleasesLockAfterNonFinalChunkFailure checks that a failed chunk
// before the final one leaves no write that the guest could still publish, so
// the sync releases the lock for each file whose final write can keep it.
func TestSyncReleasesLockAfterNonFinalChunkFailure(t *testing.T) {
	t.Parallel()
	for _, target := range []struct {
		name   string
		suffix string
		// seeded syncs once before the failing sync and then changes every
		// file, so that the failing sync writes the pending update list.
		seeded bool
	}{
		{name: "manifest", suffix: manifestSuffix},
		{name: "pending updates", suffix: pendingUpdatesSuffix, seeded: true},
		{name: "created-file record", suffix: createdFilesSuffix},
	} {
		t.Run(target.name, func(t *testing.T) {
			f := newManifestWriteFixture(t)
			if target.seeded {
				writeLargeRecordFiles(t, f.params.LocalDir, "seed")
				if _, err := f.direct.Sync(t.Context(), f.params); err != nil {
					t.Fatal(err)
				}
				var err error
				if f.previous, err = os.ReadFile(f.ds.GetWorkspacePath() + manifestSuffix); err != nil {
					t.Fatal(err)
				}
			}
			writeLargeRecordFiles(t, f.params.LocalDir, "changed")
			c, tr := failingClient(t, f.direct, f.srv.URL, f.srv.AccessToken,
				f.ds.GetWorkspacePath()+target.suffix, "internal", firstNonFinalChunk)

			res, err := c.Sync(t.Context(), f.params)
			if res != nil || connect.CodeOf(err) != connect.CodeInternal || tr.failed.Load() != 1 {
				t.Fatalf("sync = %+v, %v after %d injected failures, want internal", res, err, tr.failed.Load())
			}
			f.requireLock(t, false)
			f.requireManifest(t, f.previous)

			if _, err := f.direct.Sync(t.Context(), f.params); err != nil {
				t.Fatalf("sync without force after the failure: %v", err)
			}
			f.requireLock(t, false)
		})
	}
}

// TestSyncKeepsLockAfterFailedFinalChunkOfLargeManifest is the control of the
// test above: the same manifest keeps the lock when the SDK sent its final chunk.
func TestSyncKeepsLockAfterFailedFinalChunkOfLargeManifest(t *testing.T) {
	t.Parallel()
	f := newManifestWriteFixture(t)
	writeLargeRecordFiles(t, f.params.LocalDir, "changed")
	c, tr := failingClient(t, f.direct, f.srv.URL, f.srv.AccessToken,
		f.ds.GetWorkspacePath()+manifestSuffix, "internal", finalChunk)

	res, err := c.Sync(t.Context(), f.params)
	if res != nil || connect.CodeOf(err) != connect.CodeInternal || tr.failed.Load() != 1 {
		t.Fatalf("sync = %+v, %v after %d injected failures, want internal", res, err, tr.failed.Load())
	}
	f.requireLock(t, true)
	f.requireManifest(t, f.previous)
	requireRetainedSyncLock(t, f.direct, f.srv, f.params)
}

// TestWriteGuestRecordReportsSentFinalChunk checks, for every server status
// that leaves the outcome of a final write unknown, that only a failure of the
// final chunk reports a sent final chunk.
func TestWriteGuestRecordReportsSentFinalChunk(t *testing.T) {
	t.Parallel()
	c, srv, _ := newTestClient(t, "")
	// An unavailable status is retried until the retry budget of the chunk ends.
	// The stub does no work, so a short budget is safe.
	c.timing.retryBudget = 2 * time.Second
	body := make([]byte, 2*ChunkSize+1)
	for _, status := range []string{"internal", "unknown", "unavailable", "deadline_exceeded", "canceled", "aborted", "data_loss"} {
		for _, tc := range []struct {
			name      string
			fail      func(*sandrunv1.WriteDevSessionFileRequest) bool
			finalSent bool
		}{
			{name: "first chunk", fail: firstNonFinalChunk},
			{name: "middle chunk", fail: func(req *sandrunv1.WriteDevSessionFileRequest) bool { return req.GetOffset() == ChunkSize }},
			{name: "final chunk", fail: finalChunk, finalSent: true},
		} {
			// The stub answers every chunk that fail does not match, so the
			// write needs no dev session.
			failing, tr := failingClient(t, c, srv.URL, srv.AccessToken, "/record", status, tc.fail)
			tr.base = acknowledgeWrites{}
			finalSent, err := failing.writeGuestRecord(t.Context(), &sandrunv1.DevSession{}, "/record", body)
			if err == nil || tr.failed.Load() == 0 || finalSent != tc.finalSent {
				t.Errorf("%s of %s: finalSent = %t, %v, want %t and an error", status, tc.name, finalSent, err, tc.finalSent)
			}
		}
	}

	// A caller that stopped before the final chunk has sent no final chunk.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped, tr := failingClient(t, c, srv.URL, srv.AccessToken, "/record", "internal",
		func(*sandrunv1.WriteDevSessionFileRequest) bool { return false })
	tr.base = acknowledgeWrites{after: cancel}
	finalSent, err := stopped.writeGuestRecord(ctx, &sandrunv1.DevSession{}, "/record", body)
	if finalSent || !errors.Is(err, context.Canceled) {
		t.Errorf("canceled after the first chunk: finalSent = %t, %v, want unsent and context.Canceled", finalSent, err)
	}
}

// acknowledgeWrites acknowledges every guest file write without a guest.
type acknowledgeWrites struct {
	after func() // runs after each acknowledgement is built
}

func (a acknowledgeWrites) RoundTrip(r *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if err != nil {
		return nil, err
	}
	var req sandrunv1.WriteDevSessionFileRequest
	if err := proto.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	ack := &sandrunv1.WriteDevSessionFileResponse{
		WriteId: req.GetWriteId(), Offset: req.GetOffset(),
		Length: int64(len(req.GetData())), Finished: req.GetFinal(),
	}
	if req.GetFinal() {
		ack.SizeBytes = req.GetOffset() + int64(len(req.GetData()))
	}
	data, err := proto.Marshal(ack)
	if err != nil {
		return nil, err
	}
	if a.after != nil {
		a.after()
	}
	return &http.Response{
		StatusCode: http.StatusOK, Proto: "HTTP/2.0", ProtoMajor: 2,
		Header: http.Header{"Content-Type": {"application/proto"}},
		Body:   io.NopCloser(bytes.NewReader(data)), Request: r,
	}, nil
}
