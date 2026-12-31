// SPDX-License-Identifier: FSL-1.1-ALv2

package snapxfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/delinoio/mono/internal/fsutil"
)

func TestExportSpacePreflight(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	if err := os.Mkdir(filepath.Join(src, "dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "dir", "disk"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	const need = 1024 + 2*2048 + int64(len("data"))
	urls := &countingURLs{}
	// A nonexistent archive directory proves rejection precedes CreateTemp.
	tempDir := filepath.Join(t.TempDir(), "missing")
	tr := &Transfer{
		URLs: urls, TempDir: tempDir,
		FreeDisk: func() (int64, error) { return need - 1, nil },
	}
	_, _, err := tr.Export(t.Context(), "snap", src, 2048)
	if !errors.Is(err, ErrInsufficientExportSpace) || urls.calls != 0 {
		t.Fatalf("export = %v, URL requests = %d, want insufficient space and no URL request", err, urls.calls)
	}

	var want bytes.Buffer
	if err := fsutil.WriteTarContext(context.Background(), &want, src); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		free int64
		err  error
	}{
		{name: "exact allowance", free: need},
		{name: "probe failed", err: syscall.EIO},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBucket(t)
			tr := &Transfer{
				HTTP: b.srv.Client(), URLs: b, Logger: quietLogger(), TempDir: t.TempDir(),
				FreeDisk: func() (int64, error) { return tc.free, tc.err },
			}
			const partSize = 512
			parts, size, err := tr.Export(t.Context(), "snap", src, partSize)
			if err != nil {
				t.Fatal(err)
			}
			if size != int64(want.Len()) || len(parts) != (want.Len()+partSize-1)/partSize {
				t.Fatalf("export returned %d bytes in %d parts, want %d bytes in 512-byte parts", size, len(parts), want.Len())
			}
			for i, p := range parts {
				number := i + 1
				expected := want.Bytes()[i*partSize : min(number*partSize, want.Len())]
				hash := sha256.Sum256(expected)
				b.mu.Lock()
				uploaded := b.objects["/snap/"+strconv.Itoa(number)]
				b.mu.Unlock()
				if p.GetPartNumber() != int32(number) || p.GetSizeBytes() != int64(len(expected)) ||
					!bytes.Equal(p.GetSha256(), hash[:]) || !bytes.Equal(uploaded, expected) {
					t.Fatalf("part %d changed its bytes or metadata", number)
				}
			}
		})
	}
}

func TestExportDoesNotPackIfCanceledDuringSpaceProbe(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	urls := &countingURLs{}
	tr := &Transfer{
		URLs: urls, TempDir: filepath.Join(t.TempDir(), "missing"),
		FreeDisk: func() (int64, error) {
			cancel()
			return 0, syscall.EIO
		},
	}
	_, _, err := tr.Export(ctx, "snap", t.TempDir(), 2048)
	if !errors.Is(err, context.Canceled) || urls.calls != 0 {
		t.Fatalf("export = %v, URL requests = %d, want context.Canceled and no URL request", err, urls.calls)
	}
}

func TestExportClassifiesPackingDiskExhaustion(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "disk"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, cause := range []syscall.Errno{syscall.ENOSPC, syscall.EDQUOT} {
		t.Run(cause.Error(), func(t *testing.T) {
			urls := &countingURLs{}
			tr := &Transfer{
				URLs: urls, TempDir: t.TempDir(),
				FreeDisk: func() (int64, error) { return 1 << 20, nil },
				archiveWriter: func(f *os.File) io.Writer {
					err := &os.PathError{Op: "write", Path: f.Name(), Err: cause}
					return &failingWriter{w: f, limit: 100, err: err}
				},
			}
			_, _, err := tr.Export(t.Context(), "snap", src, 2048)
			if !IsOutOfSpace(err) || !errors.Is(err, cause) || urls.calls != 0 {
				t.Fatalf("export = %v, URL requests = %d, want local %v and no URL request", err, urls.calls, cause)
			}
			if names := listDir(t, tr.TempDir); len(names) != 0 {
				t.Fatalf("export left %v", names)
			}
		})
	}
}
