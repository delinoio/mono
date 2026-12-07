// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// copySnapshotParts copies the bucket objects of the snapshot src to the
// snapshot dst, one part at a time, as another device would upload them. The
// fake bucket keys objects by snapshot ID and part number. It stops at the
// first failure, so a failed download never reaches the upload of its part and
// a failed upload never reaches the later parts. Every error names step, the
// snapshot ID, the part number and the HTTP status or the transport error.
func copySnapshotParts(ctx context.Context, bucketURL, step, src, dst string, parts []*ownsandv1.SnapshotPart) error {
	for _, p := range parts {
		n := p.GetPartNumber()
		data, err := downloadSnapshotPart(ctx, bucketURL, src, n)
		if err != nil {
			return fmt.Errorf("%s: %w", step, err)
		}
		if err := uploadSnapshotPart(ctx, bucketURL, dst, n, data); err != nil {
			return fmt.Errorf("%s: %w", step, err)
		}
	}
	return nil
}

func downloadSnapshotPart(ctx context.Context, bucketURL, snapshotID string, part int32) ([]byte, error) {
	url := fmt.Sprintf("%s/%s/%d", bucketURL, snapshotID, part)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("download snapshot %s part %d: build request: %w", snapshotID, part, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download snapshot %s part %d: %w", snapshotID, part, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("download snapshot %s part %d: status %d", snapshotID, part, resp.StatusCode)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("download snapshot %s part %d: read body: %w", snapshotID, part, err)
	}
	return data, nil
}

func uploadSnapshotPart(ctx context.Context, bucketURL, snapshotID string, part int32, data []byte) error {
	url := fmt.Sprintf("%s/%s/%d", bucketURL, snapshotID, part)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("upload snapshot %s part %d: build request: %w", snapshotID, part, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("upload snapshot %s part %d: %w", snapshotID, part, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("upload snapshot %s part %d: status %d", snapshotID, part, resp.StatusCode)
	}
	return nil
}

// copyParts is the test-facing form of copySnapshotParts: a failure ends the
// setup of the calling test with the diagnostic of the failed part.
func copyParts(t *testing.T, bucketURL, step, src, dst string, parts []*ownsandv1.SnapshotPart) {
	t.Helper()
	if err := copySnapshotParts(t.Context(), bucketURL, step, src, dst, parts); err != nil {
		t.Fatal(err)
	}
}

func snapshotParts(numbers ...int32) []*ownsandv1.SnapshotPart {
	parts := make([]*ownsandv1.SnapshotPart, len(numbers))
	for i, n := range numbers {
		parts[i] = &ownsandv1.SnapshotPart{PartNumber: n}
	}
	return parts
}

// copyBucket serves the objects of a fake bucket and records each request as
// "METHOD /path". A handler for a request returns true when it wrote the
// response.
type copyBucket struct {
	mu       sync.Mutex
	requests []string
	objects  map[string][]byte
	handle   func(w http.ResponseWriter, r *http.Request) bool
}

func newCopyBucket(t *testing.T, handle func(w http.ResponseWriter, r *http.Request) bool) (*copyBucket, string) {
	t.Helper()
	b := &copyBucket{objects: map[string][]byte{}, handle: handle}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.requests = append(b.requests, r.Method+" "+r.URL.Path)
		if b.handle != nil && b.handle(w, r) {
			return
		}
		switch r.Method {
		case http.MethodPut:
			data, _ := io.ReadAll(r.Body)
			b.objects[r.URL.Path] = data
		case http.MethodGet:
			data, ok := b.objects[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Write(data)
		}
	}))
	t.Cleanup(srv.Close)
	return b, srv.URL
}

func (b *copyBucket) seen() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.requests...)
}

func TestCopySnapshotPartsCopiesBytesExactly(t *testing.T) {
	t.Parallel()
	b, url := newCopyBucket(t, nil)
	want := map[string][]byte{"/src/1": {0, 1, 2, 255}, "/src/2": {}, "/src/3": bytes.Repeat([]byte{7, 0}, 4096)}
	for path, data := range want {
		b.objects[path] = data
	}
	if err := copySnapshotParts(t.Context(), url, "stage", "src", "dst", snapshotParts(1, 2, 3)); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 3; n++ {
		got, ok := b.objects[fmt.Sprintf("/dst/%d", n)]
		if !ok || !bytes.Equal(got, want[fmt.Sprintf("/src/%d", n)]) {
			t.Fatalf("part %d copy = %v (present %v), want %v", n, got, ok, want[fmt.Sprintf("/src/%d", n)])
		}
	}
}

func TestCopySnapshotPartsStopsOnSourceFailure(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		handle func(w http.ResponseWriter, r *http.Request) bool
		want   []string
	}{
		{
			name: "download status",
			handle: func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodGet && r.URL.Path == "/src/2" {
					http.NotFound(w, r)
					return true
				}
				return false
			},
			want: []string{"status 404"},
		},
		{
			name: "short body",
			handle: func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodGet && r.URL.Path == "/src/2" {
					// The declared length exceeds the written bytes, so the
					// client sees an unexpected EOF while it reads the body.
					w.Header().Set("Content-Length", "10")
					w.Write([]byte("abc"))
					return true
				}
				return false
			},
			want: []string{"read body", "unexpected EOF"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b, url := newCopyBucket(t, tc.handle)
			b.objects["/src/1"] = []byte("one")
			b.objects["/src/2"] = []byte("two")
			b.objects["/src/3"] = []byte("three")
			err := copySnapshotParts(t.Context(), url, "stage import fixture", "src", "dst", snapshotParts(1, 2, 3))
			if err == nil {
				t.Fatal("copy succeeded despite a failed source download")
			}
			for _, s := range append([]string{"stage import fixture", "snapshot src", "part 2"}, tc.want...) {
				if !strings.Contains(err.Error(), s) {
					t.Fatalf("error %q does not contain %q", err, s)
				}
			}
			wantRequests := []string{"GET /src/1", "PUT /dst/1", "GET /src/2"}
			if got := b.seen(); !equalStrings(got, wantRequests) {
				t.Fatalf("requests = %v, want %v", got, wantRequests)
			}
		})
	}
}

func TestCopySnapshotPartsStopsOnDestinationFailure(t *testing.T) {
	t.Parallel()
	b, url := newCopyBucket(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut && r.URL.Path == "/dst/2" {
			http.Error(w, "injected failure", http.StatusInternalServerError)
			return true
		}
		return false
	})
	b.objects["/src/1"] = []byte("one")
	b.objects["/src/2"] = []byte("two")
	b.objects["/src/3"] = []byte("three")
	err := copySnapshotParts(t.Context(), url, "export round trip", "src", "dst", snapshotParts(1, 2, 3))
	if err == nil {
		t.Fatal("copy succeeded despite a failed destination upload")
	}
	for _, s := range []string{"export round trip", "upload snapshot dst part 2", "status 500"} {
		if !strings.Contains(err.Error(), s) {
			t.Fatalf("error %q does not contain %q", err, s)
		}
	}
	wantRequests := []string{"GET /src/1", "PUT /dst/1", "GET /src/2", "PUT /dst/2"}
	if got := b.seen(); !equalStrings(got, wantRequests) {
		t.Fatalf("requests = %v, want %v", got, wantRequests)
	}
}

func TestCopySnapshotPartsReportsTransportFailure(t *testing.T) {
	t.Parallel()
	_, url := newCopyBucket(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := copySnapshotParts(ctx, url, "stage import fixture", "src", "dst", snapshotParts(4))
	if err == nil || !strings.Contains(err.Error(), "download snapshot src part 4") || !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Fatalf("error = %v, want the download of part 4 to fail with %v", err, context.Canceled)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
