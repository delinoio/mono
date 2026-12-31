// SPDX-License-Identifier: FSL-1.1-ALv2

package snapxfer

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/fsutil"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// bucket is a fake R2 bucket with signed URLs.
type bucket struct {
	mu       sync.Mutex
	objects  map[string][]byte
	srv      *httptest.Server
	requests int
}

func newBucket(t *testing.T) *bucket {
	b := &bucket{objects: map[string][]byte{}}
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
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
	t.Cleanup(b.srv.Close)
	return b
}

func (b *bucket) RequestURLs(_ context.Context, snapshotID string, op ownsandv1.SignedUrlOperation, parts []int32) ([]*ownsandv1.SignedPartUrl, error) {
	b.mu.Lock()
	b.requests++
	b.mu.Unlock()
	var out []*ownsandv1.SignedPartUrl
	for _, p := range parts {
		out = append(out, &ownsandv1.SignedPartUrl{PartNumber: p, Url: b.srv.URL + "/" + snapshotID + "/" + strconv.Itoa(int(p)) + "?sig=secret"})
	}
	return out, nil
}

func TestExportImportRoundTrip(t *testing.T) {
	t.Parallel()
	b := newBucket(t)
	tr := &Transfer{HTTP: b.srv.Client(), URLs: b, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), TempDir: t.TempDir()}
	src := t.TempDir()
	const file = "disk/read-only/data"
	data := strings.Repeat("snapshot-", 5000)
	makeProcessSnapshot(t, src, data)
	parts, size, err := tr.Export(context.Background(), "snap", src, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) < 10 || size <= 0 || b.requests < 2 {
		t.Fatalf("parts %d size %d url requests %d", len(parts), size, b.requests)
	}
	dst := filepath.Join(t.TempDir(), "content")
	t.Cleanup(func() { removeTestTree(t, dst) })
	if err := tr.Import(context.Background(), "snap", parts, dst); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, file)); err != nil || string(got) != data {
		t.Fatalf("imported content = (%d bytes, %v), want the original bytes", len(got), err)
	}
	// The process runtime restores a snapshot by copying its disk directory.
	restored := filepath.Join(t.TempDir(), "restored")
	direct := filepath.Join(t.TempDir(), "direct")
	t.Cleanup(func() {
		removeTestTree(t, restored)
		removeTestTree(t, direct)
	})
	if err := fsutil.CopyTreeContext(context.Background(), filepath.Join(dst, "disk"), restored); err != nil {
		t.Fatal(err)
	}
	if err := fsutil.CopyTreeContext(context.Background(), filepath.Join(src, "disk"), direct); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(restored, "read-only", "data")); err != nil || string(got) != data {
		t.Fatalf("restored content = (%d bytes, %v), want the original bytes", len(got), err)
	}
	if runtime.GOOS != "windows" {
		for name, want := range map[string]os.FileMode{"read-only": 0o555, "read-only/data": 0o664} {
			requireMode(t, filepath.Join(restored, name), want)
			requireMode(t, filepath.Join(direct, name), want)
		}
	}
	// A part whose hash differs from the command is rejected.
	parts[2].Sha256[0] ^= 1
	if err := tr.Import(context.Background(), "snap", parts, filepath.Join(t.TempDir(), "c2")); err == nil {
		t.Fatal("tampered hash accepted")
	}
}

func TestImportPublishesConfinedImplicitParent(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix resolves parent components after following the confined link")
	}
	probe := t.TempDir()
	if err := os.Symlink("target", filepath.Join(probe, "probe")); err != nil {
		t.Skipf("symbolic links are not available: %v", err)
	}
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	for _, e := range []struct {
		hdr  tar.Header
		data string
	}{
		{hdr: tar.Header{Name: "real/deep/", Typeflag: tar.TypeDir, Mode: 0o700}},
		{hdr: tar.Header{Name: "alias", Typeflag: tar.TypeSymlink, Linkname: "real/deep"}},
		{hdr: tar.Header{Name: "alias/../child/file", Typeflag: tar.TypeReg, Mode: 0o640}, data: "contents"},
	} {
		e.hdr.Size = int64(len(e.data))
		if err := tw.WriteHeader(&e.hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	b := newBucket(t)
	b.objects["/snap/1"] = archive.Bytes()
	sum := sha256.Sum256(archive.Bytes())
	parts := []*ownsandv1.SnapshotPart{{PartNumber: 1, SizeBytes: int64(archive.Len()), Sha256: sum[:]}}
	tr := &Transfer{HTTP: b.srv.Client(), URLs: b, Logger: quietLogger(), TempDir: t.TempDir()}
	base := t.TempDir()
	content := filepath.Join(base, "content")
	if err := tr.Import(context.Background(), "snap", parts, content); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(content, "real", "child", "file")); err != nil || string(got) != "contents" {
		t.Fatalf("imported file = %q, %v", got, err)
	}
	requireMode(t, filepath.Join(content, "real", "child"), 0o700)
	if _, err := os.Lstat(filepath.Join(content, "child")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lexically cleaned parent exists: %v", err)
	}
	if _, err := os.Lstat(content + ".importing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging directory remains after publication: %v", err)
	}
}

func makeProcessSnapshot(t *testing.T, root, data string) {
	t.Helper()
	t.Cleanup(func() { removeTestTree(t, root) })
	dir := filepath.Join(root, "disk", "read-only")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "data")
	if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(file, 0o664); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
	}
}

func removeTestTree(t *testing.T, root string) {
	t.Helper()
	if err := fsutil.RemoveAll(root); err != nil {
		t.Errorf("remove test tree: %v", err)
	}
}

func requireMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s: mode %04o, want %04o", path, got, want)
	}
}

func TestImportArchiveClassifiesExtractionFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		err   error
		local bool
	}{
		{name: "root panic", err: fsutil.ErrTarRootPanic, local: true},
		{name: "invalid header", err: tar.ErrHeader},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "content")
			tr := &Transfer{Logger: quietLogger()}
			err := tr.importArchive(t.Context(), "snap", dst, strings.NewReader(""), func(_ context.Context, _ io.Reader, staging string) error {
				if err := os.WriteFile(filepath.Join(staging, "partial"), []byte("contents"), 0o600); err != nil {
					t.Fatal(err)
				}
				return tc.err
			})
			if !errors.Is(err, tc.err) {
				t.Fatalf("import error = %v, want %v", err, tc.err)
			}
			var local *LocalError
			if got := errors.As(err, &local); got != tc.local {
				t.Errorf("local filesystem error = %v, want %v (error: %v)", got, tc.local, err)
			}
			for _, path := range []string{dst, dst + ".importing"} {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s should be absent after failed extraction: %v", path, err)
				}
			}
		})
	}
}

func TestImportRejectsSparsePAXMetadata(t *testing.T) {
	t.Parallel()
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	for _, hdr := range []tar.Header{
		{Name: "previous", Mode: 0o600, Typeflag: tar.TypeReg},
		{Name: "marked", Mode: 0o600, Typeflag: tar.TypeReg, PAXRecords: map[string]string{"test.vendor.key": "marker"}},
	} {
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	// The writer reserves the GNU sparse namespace. Rename an inert record
	// without changing its length. The entry has no sparse map or data.
	data := bytes.Replace(archive.Bytes(), []byte("test.vendor.key="), []byte("GNU.sparse.note="), 1)

	t.Run("extract", func(t *testing.T) {
		dst := t.TempDir()
		err := fsutil.ReadTarContext(t.Context(), bytes.NewReader(data), dst)
		if err == nil || !strings.Contains(err.Error(), "sparse tar entries are unsupported") {
			t.Fatalf("extract error = %v, want sparse entry rejection", err)
		}
		if _, err := os.Lstat(filepath.Join(dst, "marked")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("marked entry should be absent: %v", err)
		}
	})

	t.Run("import", func(t *testing.T) {
		b := newBucket(t)
		b.objects["/snap/1"] = data
		sum := sha256.Sum256(data)
		parts := []*ownsandv1.SnapshotPart{{PartNumber: 1, SizeBytes: int64(len(data)), Sha256: sum[:]}}
		tr := &Transfer{HTTP: b.srv.Client(), URLs: b, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), TempDir: t.TempDir()}
		dst := filepath.Join(t.TempDir(), "content")
		err := tr.Import(t.Context(), "snap", parts, dst)
		if err == nil || !strings.Contains(err.Error(), "sparse tar entries are unsupported") {
			t.Fatalf("import error = %v, want sparse entry rejection", err)
		}
		for _, path := range []string{dst, dst + ".importing"} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("%s should be absent after failed import: %v", path, err)
			}
		}
	})
}

// TestImportRejectsSymlinkEscape imports an archive whose chained symbolic
// links resolve outside the snapshot directory and checks that nothing is
// written there and that the import fails.
func TestImportRejectsSymlinkEscape(t *testing.T) {
	t.Parallel()
	probe := t.TempDir()
	if err := os.Symlink("target", filepath.Join(probe, "probe")); err != nil {
		t.Skipf("symbolic links are not available: %v", err)
	}
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	for _, e := range []struct {
		hdr  tar.Header
		data string
	}{
		{hdr: tar.Header{Name: "a", Typeflag: tar.TypeDir, Mode: 0o755}},
		{hdr: tar.Header{Name: "a/b", Typeflag: tar.TypeSymlink, Linkname: ".."}},
		{hdr: tar.Header{Name: "l2", Typeflag: tar.TypeSymlink, Linkname: "a/b/.."}},
		{hdr: tar.Header{Name: "l2/evil", Typeflag: tar.TypeReg, Mode: 0o644}, data: "pwned"},
	} {
		hdr := e.hdr
		hdr.Size = int64(len(e.data))
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(e.data))
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	b := newBucket(t)
	b.objects["/snap/1"] = archive.Bytes()
	sum := sha256.Sum256(archive.Bytes())
	parts := []*ownsandv1.SnapshotPart{{PartNumber: 1, SizeBytes: int64(archive.Len()), Sha256: sum[:]}}
	tr := &Transfer{HTTP: b.srv.Client(), URLs: b, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), TempDir: t.TempDir()}
	base := t.TempDir()
	dst := filepath.Join(base, "content")
	err := tr.Import(context.Background(), "snap", parts, dst)
	if runtime.GOOS == "windows" {
		// Windows removes ".." elements lexically before it follows a link,
		// and os.Root does the same there, so "a/b/.." is "a" and the file
		// is "a/evil" inside the restore root. Import may accept the
		// archive, but then the file must be inside the root.
		if err == nil {
			if b, err := os.ReadFile(filepath.Join(dst, "a", "evil")); err != nil || string(b) != "pwned" {
				t.Fatalf("import accepted the archive, but a/evil is not the file in the restore root: %q, %v", b, err)
			}
		}
	} else if err == nil {
		// On other systems the link "a/b" is resolved first, so "a/b/.."
		// is the parent of the restore root.
		t.Fatal("import accepted an archive that escapes through symbolic links")
	}
	// The staging directory is the parent of the restore root ("content.importing");
	// the escape target is its parent, which is base.
	if _, err := os.Lstat(filepath.Join(base, "evil")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file written outside the restore root: %v", err)
	}
	if err != nil {
		if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("snapshot content installed after a failed import: %v", err)
		}
	}
	if _, err := os.Lstat(dst + ".importing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging directory left behind: %v", err)
	}
}

func TestPartCountLimit(t *testing.T) {
	t.Parallel()
	const partSize = int64(64 << 20)
	cases := []struct {
		size, want int64
	}{
		{0, 1},
		{1, 1},
		{partSize * maxParts, maxParts},
		{partSize*maxParts + 1, maxParts + 1},
	}
	for _, c := range cases {
		if got := partCount(c.size, partSize); got != c.want {
			t.Errorf("partCount(%d) = %d, want %d", c.size, got, c.want)
		}
	}
}

type failTransport struct{ requests int }

func (f *failTransport) RoundTrip(*http.Request) (*http.Response, error) {
	f.requests++
	return nil, io.ErrUnexpectedEOF
}

type countingURLs struct{ calls int }

func (c *countingURLs) RequestURLs(context.Context, string, ownsandv1.SignedUrlOperation, []int32) ([]*ownsandv1.SignedPartUrl, error) {
	c.calls++
	return nil, io.ErrUnexpectedEOF
}

func TestExportRejectsTooManyPartsBeforeUpload(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// The tar adds 512-byte blocks, so a 12 KiB file exceeds 10,000 bytes.
	if err := os.WriteFile(filepath.Join(dir, "big"), make([]byte, 12<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	urls := &countingURLs{}
	rt := &failTransport{}
	tr := &Transfer{HTTP: &http.Client{Transport: rt}, URLs: urls, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), TempDir: t.TempDir()}
	_, _, err := tr.Export(context.Background(), "snap", dir, 1)
	if !errors.Is(err, ErrTooManyParts) {
		t.Fatalf("err = %v, want ErrTooManyParts", err)
	}
	var tooMany *TooManyPartsError
	if !errors.As(err, &tooMany) || tooMany.Limit != maxParts || tooMany.PartCount <= maxParts {
		t.Fatalf("unexpected error details: %+v", tooMany)
	}
	if urls.calls != 0 || rt.requests != 0 {
		t.Fatalf("URL requests = %d, HTTP requests = %d, want 0", urls.calls, rt.requests)
	}
}

func TestExportRejectsAnAbsoluteLinkBeforeUpload(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	data := filepath.Join(src, "data")
	if err := os.WriteFile(data, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	// An absolute link to an ordinary file in the tree: the importer rejects
	// it, so the export must fail before it requests any upload URL.
	if err := os.Symlink(data, filepath.Join(src, "snap-link")); err != nil {
		t.Skipf("symbolic links are unavailable: %v", err)
	}
	b := newBucket(t)
	tr := &Transfer{HTTP: b.srv.Client(), URLs: b, Logger: quietLogger(), TempDir: t.TempDir()}
	parts, size, err := tr.Export(context.Background(), "snap", src, 4096)
	if err == nil {
		t.Fatal("export packed an absolute link")
	}
	if !strings.Contains(err.Error(), `"snap-link"`) || strings.Contains(err.Error(), data) {
		t.Errorf("error %q must name the entry and not the absolute target", err)
	}
	if parts != nil || size != 0 {
		t.Errorf("parts = %v, size = %d, want nil parts and zero size", parts, size)
	}
	b.mu.Lock()
	requests, objects := b.requests, len(b.objects)
	b.mu.Unlock()
	if requests != 0 || objects != 0 {
		t.Errorf("URL requests = %d, uploads = %d, want zero for both", requests, objects)
	}
	if names := listDir(t, tr.TempDir); len(names) != 0 {
		t.Errorf("export left %v", names)
	}
}

func quietLogger() *slog.Logger { return slog.New(slog.NewJSONHandler(io.Discard, nil)) }

// listDir returns the entry names of dir.
func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// urlLifetime is the lifetime of a signed URL in the control plane.
const urlLifetime = 15 * time.Minute

// clockedBucket is a fake bucket whose signed URLs expire urlLifetime after
// they were issued on a fake clock. Every served request advances the clock
// by step, so a transfer of many parts runs far longer than one lifetime.
// It records the order of URL requests and transfers. A test records other
// steps of a transfer with record.
type clockedBucket struct {
	mu      sync.Mutex
	now     time.Time
	step    time.Duration
	objects map[string][]byte
	events  []string
	batches []int
	expired int
	srv     *httptest.Server
}

func newClockedBucket(t *testing.T, step time.Duration) *clockedBucket {
	b := &clockedBucket{now: time.Unix(1_700_000_000, 0), step: step, objects: map[string][]byte{}}
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		issued, _ := strconv.ParseInt(r.URL.Query().Get("issued"), 10, 64)
		if b.now.Sub(time.Unix(issued, 0)) > urlLifetime {
			b.expired++
			http.Error(w, "expired", http.StatusForbidden)
			return
		}
		b.events = append(b.events, r.Method+" "+r.URL.Path)
		b.now = b.now.Add(b.step)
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
	t.Cleanup(b.srv.Close)
	return b
}

// record adds an event to the order of events.
func (b *clockedBucket) record(event string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, event)
}

func (b *clockedBucket) RequestURLs(_ context.Context, snapshotID string, _ ownsandv1.SignedUrlOperation, parts []int32) ([]*ownsandv1.SignedPartUrl, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.batches = append(b.batches, len(parts))
	var out []*ownsandv1.SignedPartUrl
	for _, p := range parts {
		b.events = append(b.events, "URL "+strconv.Itoa(int(p)))
		out = append(out, &ownsandv1.SignedPartUrl{PartNumber: p, Url: b.srv.URL + "/" + snapshotID + "/" + strconv.Itoa(int(p)) + "?issued=" + strconv.FormatInt(b.now.Unix(), 10)})
	}
	return out, nil
}

// TestTransferRequestsEachPartURLRightBeforeUse checks that a transfer whose
// parts take three minutes each (far longer than the 15-minute URL lifetime
// over all parts) succeeds, because each part asks for its own URL right
// before it uses it. An export hashes a part first: the test records a HASH
// event when the hash of a part is ready, so the order HASH n, URL n, PUT n
// fails when the URL request moves before the hash.
func TestTransferRequestsEachPartURLRightBeforeUse(t *testing.T) {
	t.Parallel()
	b := newClockedBucket(t, 3*time.Minute)
	tr := &Transfer{
		HTTP:      b.srv.Client(),
		URLs:      b,
		Logger:    quietLogger(),
		TempDir:   t.TempDir(),
		afterHash: func(part int32) { b.record("HASH " + strconv.Itoa(int(part))) },
	}
	src := t.TempDir()
	content := strings.Repeat("snapshot-", 5000)
	os.WriteFile(filepath.Join(src, "disk"), []byte(content), 0o600)
	parts, _, err := tr.Export(context.Background(), "snap", src, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) <= 8 {
		t.Fatalf("parts = %d, want more than 8", len(parts))
	}
	b.mu.Lock()
	exportEvents := slices.Clone(b.events)
	b.mu.Unlock()
	dst := filepath.Join(t.TempDir(), "content")
	if err := tr.Import(context.Background(), "snap", parts, dst); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "disk")); string(got) != content {
		t.Fatal("imported content differs")
	}
	b.mu.Lock()
	importEvents := slices.Clone(b.events[len(exportEvents):])
	expired := b.expired
	batches := slices.Clone(b.batches)
	b.mu.Unlock()
	if expired != 0 {
		t.Fatalf("%d requests used an expired URL", expired)
	}
	for _, n := range batches {
		if n != 1 {
			t.Fatalf("a URL request named %d parts, want 1", n)
		}
	}
	// Each part is hashed, then its URL is requested, then it is
	// transferred, all before the next part starts.
	var want []string
	for p := 1; p <= len(parts); p++ {
		want = append(want, "HASH "+strconv.Itoa(p), "URL "+strconv.Itoa(p), "PUT /snap/"+strconv.Itoa(p))
	}
	if !slices.Equal(exportEvents, want) {
		t.Fatalf("export events = %v, want %v", exportEvents, want)
	}
	var wantImport []string
	for p := 1; p <= len(parts); p++ {
		wantImport = append(wantImport, "URL "+strconv.Itoa(p), "GET /snap/"+strconv.Itoa(p))
	}
	if !slices.Equal(importEvents, wantImport) {
		t.Fatalf("import events = %v, want %v", importEvents, wantImport)
	}
}

// storeSnapshot exports content into a plain bucket and returns the bucket,
// the parts and the object paths of the parts.
func storeSnapshot(t *testing.T, content string, partSize int64) (*bucket, []*ownsandv1.SnapshotPart) {
	t.Helper()
	b := newBucket(t)
	tr := &Transfer{HTTP: b.srv.Client(), URLs: b, Logger: quietLogger(), TempDir: t.TempDir()}
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "disk"), []byte(content), 0o600)
	parts, _, err := tr.Export(context.Background(), "snap", src, partSize)
	if err != nil {
		t.Fatal(err)
	}
	return b, parts
}

// TestImportRejectsACorruptDownload checks that a part that is short, longer
// than its size or different in one byte fails the import during the download
// of that part, before the extraction starts, leaves no content and no staging
// directory, and removes the temporary archive.
func TestImportRejectsACorruptDownload(t *testing.T) {
	t.Parallel()
	content := strings.Repeat("snapshot-", 2000)
	cases := []struct {
		name   string
		mutate func([]byte) []byte
	}{
		{"missing byte", func(d []byte) []byte { return d[:len(d)-1] }},
		{"appended byte", func(d []byte) []byte { return append(slices.Clone(d), 0) }},
		{"flipped byte", func(d []byte) []byte { d = slices.Clone(d); d[len(d)/2] ^= 1; return d }},
		{"empty", func([]byte) []byte { return nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, parts := storeSnapshot(t, content, 4096)
			if len(parts) < 2 {
				t.Fatalf("fixture has %d parts, want at least 2", len(parts))
			}
			last := "/snap/" + strconv.Itoa(len(parts))
			b.mu.Lock()
			b.objects[last] = tc.mutate(b.objects[last])
			b.mu.Unlock()
			tempDir := t.TempDir()
			progress := 0
			logger := slog.New(recordHandler{
				Handler: quietLogger().Handler(),
				handle: func(record slog.Record) {
					if record.Message == "snapshot import progress" {
						progress++
					}
				},
			})
			tr := &Transfer{HTTP: b.srv.Client(), URLs: b, Logger: logger, TempDir: tempDir}
			extracted := false
			tr.afterExtract = func() { extracted = true }
			base := t.TempDir()
			dst := filepath.Join(base, "content")
			err := tr.Import(context.Background(), "snap", parts, dst)
			if err == nil {
				t.Fatal("corrupt download accepted")
			}
			if problem := corruptDownloadStageProblem(err, len(parts), progress, extracted); problem != "" {
				t.Fatal(problem)
			}
			if strings.Contains(err.Error(), "?sig=") || strings.Contains(err.Error(), b.srv.URL) {
				t.Fatalf("error leaks the signed URL: %v", err)
			}
			if names := listDir(t, base); len(names) != 0 {
				t.Fatalf("import left %v", names)
			}
			if names := listDir(t, tempDir); len(names) != 0 {
				t.Fatalf("import left temporary files %v", names)
			}
		})
	}
}

// corruptDownloadStageProblem returns a description of why err does not come
// from the download of the last of partCount parts, or "" when it does. The
// download stage wraps its error as "download part N", the extraction stage as
// "extract snapshot". The import logs one progress record per downloaded part,
// so a failure in the last part leaves partCount-1 records. extracted tells
// whether the extraction finished.
func corruptDownloadStageProblem(err error, partCount, progress int, extracted bool) string {
	msg := err.Error()
	if want := "download part " + strconv.Itoa(partCount) + ":"; !strings.Contains(msg, want) {
		return "error " + strconv.Quote(msg) + " does not name " + strconv.Quote(want)
	}
	if strings.Contains(msg, "extract snapshot") {
		return "error comes from the extraction: " + msg
	}
	if extracted {
		return "extraction finished although a part is corrupt"
	}
	if progress != partCount-1 {
		return "import logged " + strconv.Itoa(progress) + " completed parts, want " + strconv.Itoa(partCount-1)
	}
	return ""
}

// TestImportRejectsATruncatedBody checks a response that promises more bytes
// than it sends. The fixture writes the response by hand on the hijacked
// connection and flushes it, so the client really receives a nonempty body
// that is shorter than the declared length before the connection closes.
func TestImportRejectsATruncatedBody(t *testing.T) {
	t.Parallel()
	const delivered = 100
	data := bytes.Repeat([]byte("x"), 10000)
	sum := sha256.Sum256(data)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("test server does not support hijacking")
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		// A hijacked connection does not flush the buffered writer, so the
		// response is written and flushed explicitly. Closing the connection
		// before the promised length is an interrupted download.
		buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: " + strconv.Itoa(len(data)) + "\r\n\r\n")
		buf.Write(data[:delivered])
		if err := buf.Flush(); err != nil {
			t.Errorf("flush: %v", err)
		}
	}))
	defer srv.Close()
	counter := &bodyCountingTransport{base: srv.Client().Transport}
	urls := fixedURLs{url: srv.URL + "/part?sig=secret"}
	tempDir := t.TempDir()
	contentDir := filepath.Join(t.TempDir(), "content")
	tr := &Transfer{HTTP: &http.Client{Transport: counter}, URLs: urls, Logger: quietLogger(), TempDir: tempDir}
	parts := []*ownsandv1.SnapshotPart{{PartNumber: 1, SizeBytes: int64(len(data)), Sha256: sum[:]}}
	err := tr.Import(context.Background(), "snap", parts, contentDir)
	if got := counter.bytesRead(); got != delivered {
		t.Fatalf("client read %d body bytes, want the %d bytes the server sent", got, delivered)
	}
	if err == nil {
		t.Fatal("import of a truncated body succeeded")
	}
	if strings.Contains(err.Error(), "sig=") || strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("err = %v, want a sanitized failure", err)
	}
	if !strings.Contains(err.Error(), "download interrupted") {
		t.Fatalf("err = %v, want a download interruption", err)
	}
	for _, path := range []string{contentDir, contentDir + ".importing"} {
		if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("import published %s (stat error %v)", path, statErr)
		}
	}
	if names := listDir(t, tempDir); len(names) != 0 {
		t.Fatalf("import left temporary files %v", names)
	}
}

// bodyCountingTransport counts the response body bytes that the client reads.
type bodyCountingTransport struct {
	base http.RoundTripper
	mu   sync.Mutex
	n    int
}

func (c *bodyCountingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := c.base.RoundTrip(r)
	if err != nil {
		return resp, err
	}
	resp.Body = &countingBody{ReadCloser: resp.Body, c: c}
	return resp, nil
}

func (c *bodyCountingTransport) bytesRead() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

type countingBody struct {
	io.ReadCloser
	c *bodyCountingTransport
}

func (b *countingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.c.mu.Lock()
	b.c.n += n
	b.c.mu.Unlock()
	return n, err
}

type fixedURLs struct{ url string }

func (f fixedURLs) RequestURLs(_ context.Context, _ string, _ ownsandv1.SignedUrlOperation, parts []int32) ([]*ownsandv1.SignedPartUrl, error) {
	var out []*ownsandv1.SignedPartUrl
	for _, p := range parts {
		out = append(out, &ownsandv1.SignedPartUrl{PartNumber: p, Url: f.url})
	}
	return out, nil
}

// hookURLs wraps a URL source and runs hook before it answers.
type hookURLs struct {
	URLSource
	hook func(call int)
	n    int
}

func (h *hookURLs) RequestURLs(ctx context.Context, id string, op ownsandv1.SignedUrlOperation, parts []int32) ([]*ownsandv1.SignedPartUrl, error) {
	h.n++
	h.hook(h.n)
	return h.URLSource.RequestURLs(ctx, id, op, parts)
}

func TestExportRejectsFileSource(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "content")
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := newBucket(t)
	tr := &Transfer{HTTP: b.srv.Client(), URLs: b, Logger: quietLogger(), TempDir: t.TempDir()}
	parts, size, err := tr.Export(context.Background(), "snap", src, 4096)
	if err == nil {
		t.Error("export accepted a regular file source")
	}
	if parts != nil || size != 0 {
		t.Errorf("parts = %v, size = %d, want nil parts and zero size", parts, size)
	}
	b.mu.Lock()
	requests, objects := b.requests, len(b.objects)
	b.mu.Unlock()
	if requests != 0 || objects != 0 {
		t.Errorf("URL requests = %d, uploads = %d, want zero for both", requests, objects)
	}
	if names := listDir(t, tr.TempDir); len(names) != 0 {
		t.Errorf("export left %v", names)
	}
}

func TestExportStopsWhenTheContextIsDone(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "disk"), []byte(strings.Repeat("snapshot-", 5000)), 0o600)
	t.Run("before packing", func(t *testing.T) {
		urls := &countingURLs{}
		tempDir := t.TempDir()
		tr := &Transfer{HTTP: http.DefaultClient, URLs: urls, Logger: quietLogger(), TempDir: tempDir}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, _, err := tr.Export(ctx, "snap", src, 4096); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if urls.calls != 0 {
			t.Fatalf("URL requests = %d, want 0", urls.calls)
		}
		if names := listDir(t, tempDir); len(names) != 0 {
			t.Fatalf("export left %v", names)
		}
	})
	t.Run("between parts", func(t *testing.T) {
		b := newBucket(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		urls := &hookURLs{URLSource: b, hook: func(call int) {
			if call == 3 {
				cancel()
			}
		}}
		tempDir := t.TempDir()
		tr := &Transfer{HTTP: b.srv.Client(), URLs: urls, Logger: quietLogger(), TempDir: tempDir}
		if _, _, err := tr.Export(ctx, "snap", src, 4096); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if len(b.objects) != 2 {
			t.Fatalf("%d parts uploaded, want 2 (the third URL request cancelled the export)", len(b.objects))
		}
		if names := listDir(t, tempDir); len(names) != 0 {
			t.Fatalf("export left %v", names)
		}
	})
}

// cancelOnReadTransport returns HTTP 200 and cancels the export when it reads
// the response body.
type cancelOnReadTransport struct {
	cancel context.CancelFunc
}

func (c cancelOnReadTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		req.Body.Close()
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Header:     http.Header{},
		Body:       cancelOnReadBody{ctx: req.Context(), cancel: c.cancel},
		Request:    req,
	}, nil
}

type cancelOnReadBody struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func (b cancelOnReadBody) Read([]byte) (int, error) {
	b.cancel()
	return 0, b.ctx.Err()
}

func (cancelOnReadBody) Close() error { return nil }

func TestExportReturnsWhenTheTempArchiveCannotBeCreated(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	urls := &countingURLs{}
	tr := &Transfer{
		HTTP:    &http.Client{Transport: cancelOnReadTransport{cancel: cancel}},
		URLs:    urls,
		Logger:  quietLogger(),
		TempDir: filepath.Join(t.TempDir(), "missing"),
	}

	parts, size, err := tr.Export(ctx, "snap", t.TempDir(), 1<<30)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want os.ErrNotExist", err)
	}
	if parts != nil || size != 0 {
		t.Fatalf("parts = %v, size = %d, want nil parts and zero size", parts, size)
	}
	if urls.calls != 0 || ctx.Err() != nil {
		t.Fatalf("URL requests = %d, context error = %v, want no URL requests and an active context", urls.calls, ctx.Err())
	}
}

// TestExportReturnsTheContextErrorWhenItIsCancelledDuringTheResponseRead
// checks that a cancellation that arrives while the upload response body is
// read is not reported as a successful upload, for the final part too.
func TestExportReturnsTheContextErrorWhenItIsCancelledDuringTheResponseRead(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "disk"), []byte(strings.Repeat("snapshot-", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	tempDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tr := &Transfer{
		HTTP:    &http.Client{Transport: cancelOnReadTransport{cancel: cancel}},
		URLs:    fixedURLs{url: "http://upload.invalid/part?sig=secret"},
		Logger:  quietLogger(),
		TempDir: tempDir,
	}
	// One part holds the whole archive, so the canceled upload is the final one.
	type result struct {
		parts []*ownsandv1.SnapshotPart
		err   error
	}
	done := make(chan result, 1)
	go func() {
		parts, _, err := tr.Export(ctx, "snap", src, 1<<30)
		done <- result{parts, err}
	}()
	select {
	case r := <-done:
		if !errors.Is(r.err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", r.err)
		}
		if r.parts != nil {
			t.Fatalf("export returned %d parts after cancellation", len(r.parts))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("export did not stop after the context was cancelled")
	}
	if names := listDir(t, tempDir); len(names) != 0 {
		t.Fatalf("export left %v", names)
	}
}

// TestExportFailsWhenTheContextIsDoneAfterTheLastPart checks the checkpoint
// after the final upload: a context that is done by then must not turn into
// a successful export.
func TestExportFailsWhenTheContextIsDoneAfterTheLastPart(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	const disk = "snapshot disk contents"
	if err := os.WriteFile(filepath.Join(src, "disk"), []byte(disk), 0o600); err != nil {
		t.Fatalf("write snapshot fixture disk: %v", err)
	}
	b := newBucket(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	progressSeen := false
	logger := slog.New(recordHandler{
		Handler: quietLogger().Handler(),
		handle: func(record slog.Record) {
			if record.Message != "snapshot export progress" {
				return
			}
			if progressSeen {
				t.Fatal("export reported progress for more than one part")
			}
			progressSeen = true
			b.mu.Lock()
			archive, uploaded := b.objects["/snap/1"]
			count := len(b.objects)
			b.mu.Unlock()
			if !uploaded || count != 1 {
				t.Fatalf("bucket has %d parts and part 1 present = %t, want only part 1", count, uploaded)
			}
			reader := tar.NewReader(bytes.NewReader(archive))
			header, err := reader.Next()
			if err != nil {
				t.Fatalf("read uploaded tar header: %v", err)
			}
			if header.Name != "disk" || header.Typeflag != tar.TypeReg {
				t.Fatalf("uploaded tar entry = %q (type %d), want regular file disk", header.Name, header.Typeflag)
			}
			if got, err := io.ReadAll(reader); err != nil || string(got) != disk {
				t.Fatalf("uploaded disk = %q, %v, want %q", got, err, disk)
			}
			if _, err := reader.Next(); err != io.EOF {
				t.Fatalf("read end of uploaded tar: %v, want EOF", err)
			}
			// Export logs progress after its in-loop cancellation check.
			cancel()
		},
	})
	tr := &Transfer{
		HTTP:    b.srv.Client(),
		URLs:    b,
		Logger:  logger,
		TempDir: t.TempDir(),
	}
	parts, size, err := tr.Export(ctx, "snap", src, 1<<30)
	if !progressSeen {
		t.Fatalf("export returned before reporting upload progress: %v", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if parts != nil || size != 0 {
		t.Fatalf("parts = %v, size = %d, want nil parts and zero size", parts, size)
	}
}

type recordHandler struct {
	slog.Handler
	handle func(slog.Record)
}

func (h recordHandler) Handle(_ context.Context, record slog.Record) error {
	h.handle(record)
	return nil
}

func TestImportStopsWhenTheContextIsDone(t *testing.T) {
	t.Parallel()
	b := newBucket(t)
	src := t.TempDir()
	makeProcessSnapshot(t, src, strings.Repeat("snapshot-", 5000))
	export := &Transfer{HTTP: b.srv.Client(), URLs: b, Logger: quietLogger(), TempDir: t.TempDir()}
	parts, _, err := export.Export(context.Background(), "snap", src, 4096)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		run  func(cancel context.CancelFunc) *Transfer
	}{
		{"during the download", func(cancel context.CancelFunc) *Transfer {
			urls := &hookURLs{URLSource: b, hook: func(call int) {
				if call == 3 {
					cancel()
				}
			}}
			return &Transfer{HTTP: b.srv.Client(), URLs: urls, Logger: quietLogger()}
		}},
		{"after the extraction, before the publication", func(cancel context.CancelFunc) *Transfer {
			return &Transfer{HTTP: b.srv.Client(), URLs: b, Logger: quietLogger(), afterExtract: cancel}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tr := tc.run(cancel)
			tr.TempDir = t.TempDir()
			base := t.TempDir()
			t.Cleanup(func() { removeTestTree(t, base) })
			err := tr.Import(ctx, "snap", parts, filepath.Join(base, "content"))
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
			if names := listDir(t, base); len(names) != 0 {
				t.Fatalf("import left %v", names)
			}
			if names := listDir(t, tr.TempDir); len(names) != 0 {
				t.Fatalf("import left temporary files %v", names)
			}
		})
	}
}

// firstWriteSignal wraps an archive writer and closes seen after the first
// write of at least one byte, so a test knows that body bytes of a download
// have arrived at the archive.
type firstWriteSignal struct {
	w    io.Writer
	once sync.Once
	seen chan struct{}
}

func (f *firstWriteSignal) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if n > 0 {
		f.once.Do(func() { close(f.seen) })
	}
	return n, err
}

// stallingPartServer serves one part as a chunked body: it writes firstChunk
// bytes, flushes them and then stalls without serving a byte more, until the
// client goes away or the test releases it. It reports the first flush on
// started and the observed disconnect on disconnected.
type stallingPartServer struct {
	srv          *httptest.Server
	firstChunk   int
	started      chan struct{}
	disconnected chan struct{}
	release      chan struct{}
	served       atomic.Int64
}

func newStallingPartServer(t *testing.T, firstChunk int) *stallingPartServer {
	s := &stallingPartServer{
		firstChunk:   firstChunk,
		started:      make(chan struct{}),
		disconnected: make(chan struct{}),
		release:      make(chan struct{}),
	}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// No Content-Length: the body is chunked and has no declared end.
		n, err := w.Write(make([]byte, s.firstChunk))
		s.served.Add(int64(n))
		if err != nil {
			return
		}
		w.(http.Flusher).Flush()
		close(s.started)
		select {
		case <-r.Context().Done():
			close(s.disconnected)
		case <-s.release:
		}
	}))
	// Cleanups run last in, first out: release the stalled handler before
	// the server waits for its handlers to return.
	t.Cleanup(s.srv.Close)
	t.Cleanup(func() { close(s.release) })
	return s
}

// TestImportStopsAnActiveDownloadWhenTheContextIsDone cancels an import
// while the body of a part is open and its server has stalled. The download
// request must follow the caller's context: the import returns
// context.Canceled promptly, the server sees the client go away, it serves no
// byte after the cancellation, and the import leaves no temporary archive and
// no staging directory. Under a download that ignores the context, the read
// of the body blocks until the server ends the response.
func TestImportStopsAnActiveDownloadWhenTheContextIsDone(t *testing.T) {
	t.Parallel()
	const firstChunk = 2048
	const wait = 5 * time.Second
	s := newStallingPartServer(t, firstChunk)
	// The part is far longer than the bytes that the server sends, and its
	// hash is never compared: the import must stop before it gets there.
	parts := []*ownsandv1.SnapshotPart{{PartNumber: 1, SizeBytes: 1 << 20, Sha256: make([]byte, sha256.Size)}}
	urls := &staticURLs{url: s.srv.URL + "/snap/1"}
	arrived := &firstWriteSignal{seen: make(chan struct{})}
	tr := &Transfer{
		HTTP:    s.srv.Client(),
		URLs:    urls,
		Logger:  quietLogger(),
		TempDir: t.TempDir(),
		archiveWriter: func(f *os.File) io.Writer {
			arrived.w = f
			return arrived
		},
	}
	base := t.TempDir()
	t.Cleanup(func() { removeTestTree(t, base) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- tr.Import(ctx, "snap", parts, filepath.Join(base, "content")) }()
	// Wait until body bytes have reached the archive.
	for _, ch := range []chan struct{}{s.started, arrived.seen} {
		select {
		case <-ch:
		case err := <-result:
			t.Fatalf("import returned before the body arrived: %v", err)
		case <-time.After(wait):
			t.Fatal("the body bytes did not arrive")
		}
	}
	// Let the import go back into the read of the stalled body, where only
	// the cancellation of the request can end it. A shorter pause only makes
	// a download that ignores the context harder to catch; it cannot fail a
	// correct import.
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(wait):
		t.Fatal("the import did not return after the cancellation")
	}
	select {
	case <-s.disconnected:
	case <-time.After(wait):
		t.Fatal("the server did not see the client go away")
	}
	if got := s.served.Load(); got != firstChunk {
		t.Fatalf("server served %d bytes, want only the first %d", got, firstChunk)
	}
	if names := listDir(t, base); len(names) != 0 {
		t.Fatalf("import left %v", names)
	}
	if names := listDir(t, tr.TempDir); len(names) != 0 {
		t.Fatalf("import left temporary files %v", names)
	}
}

// staticURLs answers every request with one URL.
type staticURLs struct{ url string }

func (u *staticURLs) RequestURLs(_ context.Context, _ string, _ ownsandv1.SignedUrlOperation, parts []int32) ([]*ownsandv1.SignedPartUrl, error) {
	var out []*ownsandv1.SignedPartUrl
	for _, p := range parts {
		out = append(out, &ownsandv1.SignedPartUrl{PartNumber: p, Url: u.url})
	}
	return out, nil
}

// diskBucket is a fake bucket that keeps every object in a file, so a test
// of large parts holds no part in memory on the server side.
func newDiskBucket(t *testing.T, dir string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := filepath.Join(dir, strings.ReplaceAll(strings.TrimPrefix(r.URL.Path, "/"), "/", "_"))
		switch r.Method {
		case http.MethodPut:
			f, err := os.Create(path)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_, err = io.Copy(f, r.Body)
			f.Close()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
		case http.MethodGet:
			http.ServeFile(w, r, path)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type pathURLs struct{ base string }

func (p pathURLs) RequestURLs(_ context.Context, id string, _ ownsandv1.SignedUrlOperation, parts []int32) ([]*ownsandv1.SignedPartUrl, error) {
	var out []*ownsandv1.SignedPartUrl
	for _, n := range parts {
		out = append(out, &ownsandv1.SignedPartUrl{PartNumber: n, Url: p.base + "/" + id + "/" + strconv.Itoa(int(n))})
	}
	return out, nil
}

// diskMarker is the value that TestLargePartTransferUsesBoundedMemory writes
// in the middle of its sparse disk. The test reads it back after the import,
// so a hash or position error shows up as a missing or displaced marker.
const diskMarker = "middle"

// writeDiskMarker writes marker at off of f and reports a failed or short
// write, so a broken setup fails the test instead of weakening its check.
func writeDiskMarker(f *os.File, off int64, marker string) error {
	n, err := f.WriteAt([]byte(marker), off)
	if err != nil {
		return err
	}
	if n != len(marker) {
		return io.ErrShortWrite
	}
	return nil
}

// readDiskMarker reads len(marker) bytes at off of the file at path with one
// ReadAt, never the whole file, and reports whether they equal marker.
func readDiskMarker(path string, off int64, marker string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	got := make([]byte, len(marker))
	if _, err := f.ReadAt(got, off); err != nil {
		return false, err
	}
	return string(got) == marker, nil
}

// TestLargePartTransferUsesBoundedMemory exports and imports one part that is
// far larger than the memory budget and checks that the allocations of the
// whole process stay a small fraction of the part size. A transfer that
// materializes the part allocates at least its size. After the import it
// reads the marker in the middle of the imported disk with one ReadAt.
func TestLargePartTransferUsesBoundedMemory(t *testing.T) { //nolint:paralleltest // Not parallel: measures allocations across the process.
	if testing.Short() {
		t.Skip("writes about 150 MiB of temporary files")
	}
	const partSize = 32 << 20
	const budget = 8 << 20
	src := t.TempDir()
	f, err := os.Create(filepath.Join(src, "disk"))
	if err != nil {
		t.Fatal(err)
	}
	// A sparse file: the pattern in the middle makes the hash depend on position.
	if err := f.Truncate(partSize - 4096); err != nil {
		t.Fatal(err)
	}
	if err := writeDiskMarker(f, partSize/2, diskMarker); err != nil {
		t.Fatalf("setup: write the marker: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("setup: close the disk: %v", err)
	}
	srv := newDiskBucket(t, t.TempDir())
	tr := &Transfer{HTTP: srv.Client(), URLs: pathURLs{base: srv.URL}, Logger: quietLogger(), TempDir: t.TempDir()}

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	parts, size, err := tr.Export(context.Background(), "snap", src, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "content")
	if err := tr.Import(context.Background(), "snap", parts, dst); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	if len(parts) != 1 || size < partSize-4096 {
		t.Fatalf("parts %d, size %d: the test needs one large part", len(parts), size)
	}
	if grown := after.TotalAlloc - before.TotalAlloc; grown > budget {
		t.Fatalf("a %d byte part allocated %d bytes, budget %d", size, grown, budget)
	}
	info, err := os.Stat(filepath.Join(dst, "disk"))
	if err != nil || info.Size() != partSize-4096 {
		t.Fatalf("imported file: %v %v", info, err)
	}
	// The marker read happens after the allocation measurement and reads
	// only len(diskMarker) bytes.
	if ok, err := readDiskMarker(filepath.Join(dst, "disk"), partSize/2, diskMarker); err != nil || !ok {
		t.Fatalf("imported disk: marker %q at offset %d = (%v, %v), want it present", diskMarker, partSize/2, ok, err)
	}
}

// TestPutSendsAnExactLengthReplayableBody checks the upload request: exact
// Content-Length, the bytes of the archive and a body that can be replayed.
func TestPutSendsAnExactLengthReplayableBody(t *testing.T) {
	t.Parallel()
	data := strings.Repeat("0123456789", 1000)
	f, err := os.CreateTemp(t.TempDir(), "part")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("prefix" + data); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		got, err := io.ReadAll(r.Body)
		if r.Method != http.MethodPut || r.ContentLength != int64(len(data)) || string(got) != data || err != nil {
			t.Errorf("PUT replay: method=%s length=%d body matches=%v err=%v", r.Method, r.ContentLength, string(got) == data, err)
		}
		if r.Referer() != "" {
			t.Error("storage received a Referer header")
		}
		switch r.URL.Path {
		case "/first":
			http.Redirect(w, r, "/second?sig=next", http.StatusTemporaryRedirect)
		case "/second":
			http.Redirect(w, r, "/final?sig=last", http.StatusPermanentRedirect)
		case "/final":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	tr := &Transfer{HTTP: NewHTTPClient(5 * time.Second), Logger: quietLogger()}
	if err := tr.put(t.Context(), srv.URL+"/first?sig=initial", f, 6, int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if got := requests.Load(); got != 3 {
		t.Fatalf("storage received %d requests, want 3", got)
	}
}

// TestExportAndImportReturnTheContextErrorBeforeCreatingTheTempArchive checks
// that an already ended context returns its own error, unwrapped, before
// either method touches the temporary directory, even when it is unavailable.
func TestExportAndImportReturnTheContextErrorBeforeCreatingTheTempArchive(t *testing.T) {
	t.Parallel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	canceled, cancelCanceled := context.WithCancel(context.Background())
	cancelCanceled()
	parts := []*ownsandv1.SnapshotPart{{PartNumber: 1, SizeBytes: 1, Sha256: make([]byte, sha256.Size)}}
	cases := []struct {
		name string
		ctx  context.Context
		want error
	}{
		{"canceled", canceled, context.Canceled},
		{"expired", expired, context.DeadlineExceeded},
	}
	for _, tc := range cases {
		for _, unavailable := range []bool{true, false} {
			name := tc.name + "/writable"
			if unavailable {
				name = tc.name + "/unavailable"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				tempDir := t.TempDir()
				if unavailable {
					tempDir = filepath.Join(tempDir, "missing")
				}
				urls := &countingURLs{}
				tr := &Transfer{HTTP: &http.Client{}, URLs: urls, Logger: quietLogger(), TempDir: tempDir}
				p, size, err := tr.Export(tc.ctx, "snap", t.TempDir(), 1<<20)
				if err != tc.want || p != nil || size != 0 {
					t.Fatalf("Export = %v, %d, %v, want nil, 0, %v", p, size, err, tc.want)
				}
				content := filepath.Join(t.TempDir(), "content")
				if err := tr.Import(tc.ctx, "snap", parts, content); err != tc.want {
					t.Fatalf("Import err = %v, want %v", err, tc.want)
				}
				if urls.calls != 0 {
					t.Fatalf("URL requests = %d, want 0", urls.calls)
				}
				if _, err := os.Stat(content); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("content dir stat err = %v, want not exist", err)
				}
				if !unavailable {
					if names := listDir(t, tempDir); len(names) != 0 {
						t.Fatalf("temp dir = %v, want empty", names)
					}
				}
			})
		}
	}
}

// TestImportReturnsTheFilesystemErrorWhenTheTempDirIsUnavailable keeps the
// active-context case: valid parts and a missing temporary directory fail
// with the filesystem error.
func TestImportReturnsTheFilesystemErrorWhenTheTempDirIsUnavailable(t *testing.T) {
	t.Parallel()
	parts := []*ownsandv1.SnapshotPart{{PartNumber: 1, SizeBytes: 1, Sha256: make([]byte, sha256.Size)}}
	tr := &Transfer{HTTP: &http.Client{}, URLs: &countingURLs{}, Logger: quietLogger(), TempDir: filepath.Join(t.TempDir(), "missing")}
	if err := tr.Import(context.Background(), "snap", parts, filepath.Join(t.TempDir(), "content")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want os.ErrNotExist", err)
	}
}

// failingWriter writes the first limit bytes and then fails with err, as a
// full disk does after the preflight passed.
type failingWriter struct {
	w     io.Writer
	limit int
	err   error
}

func (f *failingWriter) Write(p []byte) (int, error) {
	if f.limit <= 0 {
		return 0, f.err
	}
	if len(p) > f.limit {
		n, _ := f.w.Write(p[:f.limit])
		f.limit = 0
		return n, f.err
	}
	f.limit -= len(p)
	return f.w.Write(p)
}

// TestImportTagsAFailedArchiveWriteAsLocal checks that a write error of the
// temporary archive is a local error (out of space for ENOSPC), keeps no
// content, and leaves the download error classes alone: a hash mismatch is
// not local and a canceled import returns the context error.
func TestImportTagsAFailedArchiveWriteAsLocal(t *testing.T) {
	t.Parallel()
	content := strings.Repeat("snapshot-", 2000)
	b, parts := storeSnapshot(t, content, 4096)
	run := func(t *testing.T, ctx context.Context, parts []*ownsandv1.SnapshotPart, wrap func(*os.File) io.Writer) error {
		tempDir := t.TempDir()
		tr := &Transfer{HTTP: b.srv.Client(), URLs: b, Logger: quietLogger(), TempDir: tempDir, archiveWriter: wrap}
		base := t.TempDir()
		err := tr.Import(ctx, "snap", parts, filepath.Join(base, "content"))
		if _, statErr := os.Stat(filepath.Join(base, "content")); err != nil && statErr == nil {
			t.Fatal("failed import left content")
		}
		if left, _ := os.ReadDir(tempDir); len(left) != 0 {
			t.Fatalf("temporary archive left behind: %v", left)
		}
		return err
	}
	enospc := func(f *os.File) io.Writer {
		return &failingWriter{w: f, limit: 100, err: &os.PathError{Op: "write", Path: f.Name(), Err: syscall.ENOSPC}}
	}
	t.Run("out of space", func(t *testing.T) {
		err := run(t, context.Background(), parts, enospc)
		var local *LocalError
		if !errors.As(err, &local) || !IsOutOfSpace(err) || !errors.Is(err, syscall.ENOSPC) {
			t.Fatalf("err = %v, want a local out-of-space error", err)
		}
	})
	t.Run("other write error", func(t *testing.T) {
		err := run(t, context.Background(), parts, func(f *os.File) io.Writer {
			return &failingWriter{w: f, limit: 100, err: syscall.EIO}
		})
		var local *LocalError
		if !errors.As(err, &local) || IsOutOfSpace(err) {
			t.Fatalf("err = %v, want a local error that is not out of space", err)
		}
	})
	t.Run("hash mismatch", func(t *testing.T) {
		bad := make([]*ownsandv1.SnapshotPart, len(parts))
		for i, p := range parts {
			bad[i] = &ownsandv1.SnapshotPart{PartNumber: p.GetPartNumber(), SizeBytes: p.GetSizeBytes(), Sha256: slices.Clone(p.GetSha256())}
		}
		bad[0].Sha256[0] ^= 1
		err := run(t, context.Background(), bad, nil)
		var local *LocalError
		if err == nil || errors.As(err, &local) {
			t.Fatalf("err = %v, want a non-local mismatch error", err)
		}
	})
	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		err := run(t, ctx, parts, func(f *os.File) io.Writer {
			cancel()
			return f
		})
		var local *LocalError
		if !errors.Is(err, context.Canceled) || errors.As(err, &local) {
			t.Fatalf("err = %v, want the context error", err)
		}
	})
}

// interruptedBody delivers the bytes of its first non-empty read together with
// err, the way a connection that resets mid-read can return n > 0 and a
// non-EOF error from one call.
type interruptedBody struct {
	io.ReadCloser
	err error
}

func (b *interruptedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 && (err == nil || err == io.EOF) {
		err = b.err
	}
	return n, err
}

// interruptingTransport wraps every response body in an interruptedBody.
type interruptingTransport struct {
	base http.RoundTripper
	err  error
}

func (t *interruptingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err == nil {
		resp.Body = &interruptedBody{ReadCloser: resp.Body, err: t.err}
	}
	return resp, err
}

// TestImportKeepsTheLocalWriteErrorWhenTheBodyAlsoFails checks that a read of
// the body that returns bytes together with an interruption does not hide a
// failed write of those bytes: the copy returns the write error, so the import
// reports the local error, not a download interruption. A download-only
// failure stays sanitized and a canceled import returns the context error.
func TestImportKeepsTheLocalWriteErrorWhenTheBodyAlsoFails(t *testing.T) {
	t.Parallel()
	content := strings.Repeat("snapshot-", 2000)
	b, parts := storeSnapshot(t, content, 4096)
	const secret = "https://bucket.example/part?sig=secret"
	run := func(t *testing.T, ctx context.Context, wrap func(*os.File) io.Writer) error {
		tempDir := t.TempDir()
		client := &http.Client{Transport: &interruptingTransport{base: b.srv.Client().Transport, err: errors.New("read " + secret + ": connection reset by peer")}}
		tr := &Transfer{HTTP: client, URLs: b, Logger: quietLogger(), TempDir: tempDir, archiveWriter: wrap}
		base := t.TempDir()
		err := tr.Import(ctx, "snap", parts, filepath.Join(base, "content"))
		if err == nil {
			t.Fatal("import with an interrupted body succeeded")
		}
		if _, statErr := os.Stat(filepath.Join(base, "content")); statErr == nil {
			t.Fatal("failed import left content")
		}
		if left, _ := os.ReadDir(tempDir); len(left) != 0 {
			t.Fatalf("partial archive left behind: %v", left)
		}
		if strings.Contains(err.Error(), "sig=") {
			t.Fatalf("err = %v, want no signed URL", err)
		}
		return err
	}
	failing := func(werr error) func(*os.File) io.Writer {
		return func(f *os.File) io.Writer {
			return &failingWriter{w: f, limit: 0, err: werr}
		}
	}
	t.Run("out of space", func(t *testing.T) {
		t.Parallel()
		err := run(t, context.Background(), failing(syscall.ENOSPC))
		var local *LocalError
		if !errors.As(err, &local) || !IsOutOfSpace(err) || !errors.Is(err, syscall.ENOSPC) {
			t.Fatalf("err = %v, want a local out-of-space error", err)
		}
	})
	t.Run("other write error", func(t *testing.T) {
		t.Parallel()
		err := run(t, context.Background(), failing(syscall.EIO))
		var local *LocalError
		if !errors.As(err, &local) || IsOutOfSpace(err) || !errors.Is(err, syscall.EIO) {
			t.Fatalf("err = %v, want a local error that is not out of space", err)
		}
	})
	t.Run("read-only file system", func(t *testing.T) {
		t.Parallel()
		err := run(t, context.Background(), failing(syscall.EROFS))
		var local *LocalError
		if !errors.As(err, &local) || IsOutOfSpace(err) || !errors.Is(err, syscall.EROFS) {
			t.Fatalf("err = %v, want a local read-only error", err)
		}
	})
	t.Run("download only", func(t *testing.T) {
		t.Parallel()
		err := run(t, context.Background(), nil)
		var local *LocalError
		if errors.As(err, &local) || !strings.Contains(err.Error(), "download interrupted") {
			t.Fatalf("err = %v, want a sanitized download interruption", err)
		}
	})
	t.Run("canceled", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		err := run(t, ctx, func(f *os.File) io.Writer {
			cancel()
			return f
		})
		var local *LocalError
		if !errors.Is(err, context.Canceled) || errors.As(err, &local) {
			t.Fatalf("err = %v, want the context error", err)
		}
	})
}

func TestImportReportsExtractedFileSyncError(t *testing.T) {
	t.Parallel()
	for _, cause := range []error{syscall.ENOSPC, syscall.EDQUOT, syscall.EIO} {
		t.Run(cause.Error(), func(t *testing.T) {
			const data = "snapshot disk"
			b, parts := storeSnapshot(t, data, 4096)
			tempDir := t.TempDir()
			content := filepath.Join(t.TempDir(), "content")
			var flushed *os.File
			tr := &Transfer{
				HTTP: b.srv.Client(), URLs: b, Logger: quietLogger(), TempDir: tempDir,
				syncImportFile: func(f *os.File) error {
					flushed = f
					info, err := f.Stat()
					if err != nil || info.Size() != int64(len(data)) || filepath.Base(f.Name()) != "disk" {
						t.Errorf("flush descriptor = (%v, %v), want the written disk", info, err)
					}
					return cause
				},
			}
			err := tr.Import(t.Context(), "snap", parts, content)
			var local *LocalError
			if !errors.Is(err, cause) || !errors.As(err, &local) || IsOutOfSpace(err) != (cause != syscall.EIO) {
				t.Fatalf("import error = %v, want a local %v", err, cause)
			}
			if flushed == nil {
				t.Fatal("import did not flush the extracted file")
			}
			if err := flushed.Close(); !errors.Is(err, os.ErrClosed) {
				t.Errorf("close after failed flush = %v, want an already closed file", err)
			}
			for _, path := range []string{content, content + ".importing"} {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("failed extraction left %s: %v", path, err)
				}
			}
			if left, err := os.ReadDir(tempDir); err != nil || len(left) != 0 {
				t.Errorf("failed extraction left temporary files: %v, %v", left, err)
			}
		})
	}
}
