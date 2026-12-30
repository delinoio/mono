// SPDX-License-Identifier: FSL-1.1-ALv2

// Package snapxfer exports snapshots to R2 and imports them with signed
// URLs. A snapshot travels as one tar stream of its content directory,
// split into parts of the size that the export command names. The agent
// asks for the signed URL of one part right before it transfers that part,
// so a transfer may run longer than the 15-minute URL lifetime. It streams
// every part between the temporary archive on disk and the network, so its
// memory use does not depend on the part size. Every step of a transfer
// stops once the context is done. Signed URLs are never logged.
package snapxfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"syscall"

	"github.com/delinoio/mono/internal/fsutil"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// maxParts bounds the part count of an export and of an import. It matches
// the control plane's per-snapshot part limit.
const maxParts = 10000

// ErrTooManyParts reports that a snapshot needs more parts than maxParts.
var ErrTooManyParts = errors.New("snapxfer: snapshot needs more parts than the limit")

// TooManyPartsError carries the part count and limit of a rejected export.
type TooManyPartsError struct {
	PartCount int64
	Limit     int64
}

func (e *TooManyPartsError) Error() string {
	return fmt.Sprintf("snapxfer: snapshot needs %d parts; the limit is %d", e.PartCount, e.Limit)
}

func (e *TooManyPartsError) Is(target error) bool { return target == ErrTooManyParts }

// partCount returns how many parts of partSize bytes hold size bytes, at
// least 1. It computes in int64, so callers narrow only after checking the
// limit.
func partCount(size, partSize int64) int64 {
	n := size / partSize
	if size%partSize != 0 {
		n++
	}
	return max(n, 1)
}

// LocalError wraps a failure of the local filesystem during a transfer, such
// as a full disk or a failed write of the temporary archive. It is distinct
// from a network or verification failure of a part. Its text holds local
// paths only, never a signed URL.
type LocalError struct {
	Err error
}

func (e *LocalError) Error() string { return "snapxfer: local filesystem: " + e.Err.Error() }
func (e *LocalError) Unwrap() error { return e.Err }

// IsOutOfSpace reports whether err is a local failure caused by a full disk
// or an exceeded quota.
func IsOutOfSpace(err error) bool {
	var local *LocalError
	return errors.As(err, &local) && IsDiskExhausted(err)
}

// localFSError tags err as a local filesystem failure. It keeps context
// errors and nil as they are.
func localFSError(err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return &LocalError{Err: err}
}

// isFilesystemError reports whether err comes from a filesystem call and not
// from the content of the archive.
func isFilesystemError(err error) bool {
	var pathErr *fs.PathError
	var linkErr *os.LinkError
	var errno syscall.Errno
	return errors.As(err, &pathErr) || errors.As(err, &linkErr) || errors.As(err, &errno)
}

// URLSource asks the control plane for signed part URLs.
type URLSource interface {
	RequestURLs(ctx context.Context, snapshotID string, op ownsandv1.SignedUrlOperation, parts []int32) ([]*ownsandv1.SignedPartUrl, error)
}

// Transfer runs exports and imports.
type Transfer struct {
	HTTP   *http.Client
	URLs   URLSource
	Logger *slog.Logger
	// TempDir holds the packed tar stream during a transfer.
	TempDir string
	// FreeDisk measures available bytes on the state volume for export. A
	// missing or failed measurement lets packing handle disk errors.
	FreeDisk func() (int64, error)

	// afterExtract runs in tests after Import extracted the staging
	// directory and before the final cancellation check and the rename.
	afterExtract func()
	// archiveWriter wraps the temporary archive in tests so that they can
	// fail its writes. It is nil in production.
	archiveWriter func(*os.File) io.Writer
	// syncImportFile replaces the extracted file flush in tests.
	syncImportFile func(*os.File) error
	// afterHash runs in tests after Export hashed part p and before it asks
	// for the upload URL of that part. It is nil in production.
	afterHash func(part int32)
}

// partURL asks the control plane for the signed URL of one part. Callers
// ask right before they use the URL, because it expires after 15 minutes.
func (t *Transfer) partURL(ctx context.Context, snapshotID string, op ownsandv1.SignedUrlOperation, part int32) (string, error) {
	got, err := t.URLs.RequestURLs(ctx, snapshotID, op, []int32{part})
	if err != nil {
		return "", err
	}
	for _, u := range got {
		if u.GetPartNumber() == part && u.GetUrl() != "" {
			return u.GetUrl(), nil
		}
	}
	return "", fmt.Errorf("snapxfer: no signed URL for part %d", part)
}

// Export packs contentDir, uploads it in parts of partSize bytes and
// returns the parts with their SHA-256 and the total size. For each part it
// first hashes the part on disk, then asks for the part's upload URL and
// streams the part from the temporary archive, so it holds no part in
// memory. It returns the context error, and removes the temporary archive,
// when ctx is done at any step.
func (t *Transfer) Export(ctx context.Context, snapshotID, contentDir string, partSize int64) ([]*ownsandv1.SnapshotPart, int64, error) {
	if partSize <= 0 {
		return nil, 0, errors.New("snapxfer: part size must be positive")
	}
	// An ended context returns its own error before any temporary I/O.
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if t.FreeDisk != nil {
		free, err := t.FreeDisk()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, 0, ctxErr
		}
		if err == nil {
			if err := checkExportSpace(ctx, contentDir, free); err != nil {
				return nil, 0, err
			}
		}
	}
	tmp, err := os.CreateTemp(t.TempDir, ".export-"+snapshotID+"-*.tar")
	if err != nil {
		return nil, 0, localFSError(err)
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	var archive io.Writer = tmp
	if t.archiveWriter != nil {
		archive = t.archiveWriter(tmp)
	}
	if err := fsutil.WriteTarContext(ctx, archive, contentDir); err != nil {
		if isFilesystemError(err) {
			err = localFSError(err)
		}
		return nil, 0, fmt.Errorf("snapxfer: pack snapshot: %w", err)
	}
	size, err := tmp.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, 0, err
	}
	count64 := partCount(size, partSize)
	if count64 > maxParts {
		// Reject before the first URL request so that no part is uploaded.
		return nil, 0, &TooManyPartsError{PartCount: count64, Limit: maxParts}
	}
	count := int32(count64)
	parts := make([]*ownsandv1.SnapshotPart, 0, count)
	for p := int32(1); p <= count; p++ {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		off := int64(p-1) * partSize
		n := min(partSize, size-off)
		// Hash first: the URL clock starts only when the URL is issued.
		hash := sha256.New()
		if _, err := fsutil.CopyContext(ctx, hash, io.NewSectionReader(tmp, off, n)); err != nil {
			return nil, 0, fmt.Errorf("snapxfer: hash part %d: %w", p, err)
		}
		if t.afterHash != nil {
			t.afterHash(p)
		}
		url, err := t.partURL(ctx, snapshotID, ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_UPLOAD, p)
		if err != nil {
			return nil, 0, err
		}
		if err := t.put(ctx, url, tmp, off, n); err != nil {
			return nil, 0, fmt.Errorf("snapxfer: upload part %d: %w", p, err)
		}
		// A cancellation during the upload must not turn into a success.
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		parts = append(parts, &ownsandv1.SnapshotPart{PartNumber: p, SizeBytes: n, Sha256: hash.Sum(nil)})
		t.Logger.Info("snapshot export progress", "snapshot_id", snapshotID, "part_number", p, "part_count", count, "size_bytes", n)
	}
	// The loop-top check covers only the next part; check once more so that
	// a cancellation during the final part is reported.
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	return parts, size, nil
}

// put uploads the n bytes of f at off with an exact Content-Length. The
// body is a section reader, so no copy of the part is held in memory, and
// GetBody hands out a fresh section so that the transport can replay the
// body after a redirect or a retry.
func (t *Transfer) put(ctx context.Context, url string, f *os.File, off, n int64) error {
	body := func() io.ReadCloser {
		if n == 0 {
			return http.NoBody
		}
		return io.NopCloser(io.NewSectionReader(f, off, n))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, body())
	if err != nil {
		return errors.New("invalid signed URL")
	}
	req.ContentLength = n
	req.GetBody = func() (io.ReadCloser, error) { return body(), nil }
	resp, err := t.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// The error text of net/http contains the URL; do not wrap it.
		return errors.New("upload request failed")
	}
	defer resp.Body.Close()
	// Drain a bounded part of the response so that the connection can be
	// reused. A cancellation that interrupts this read is reported, so that
	// a cancelled upload never counts as done. Any other read error after
	// the response headers is ignored on purpose: the status line already
	// tells whether the object store accepted the part, and a broken tail of
	// the body must not fail an accepted upload.
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16)); err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("upload returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// Import downloads the parts, checks each size and SHA-256 against the
// import command (never against hashes stored in R2) and extracts the
// snapshot into contentDir, which must not exist yet. It asks for the
// download URL of a part right before it downloads that part and streams
// the part to the temporary archive while it hashes it, so it holds no part
// in memory. A part that is short, longer than its size or different from
// its hash fails the import before any extraction. When ctx is done, it
// returns the context error and publishes nothing: it removes the temporary
// archive and the staging directory, and it checks ctx once more right
// before the rename that publishes contentDir. Extraction flushes each file
// before closing its writer so local writeback errors also stop the import.
func (t *Transfer) Import(ctx context.Context, snapshotID string, parts []*ownsandv1.SnapshotPart, contentDir string) error {
	if len(parts) == 0 || len(parts) > maxParts {
		return errors.New("snapxfer: import needs between 1 and 10000 parts")
	}
	for i, p := range parts {
		if p.GetPartNumber() != int32(i+1) || p.GetSizeBytes() < 0 || len(p.GetSha256()) != sha256.Size {
			return errors.New("snapxfer: import parts must be numbered from 1 with a size and a SHA-256")
		}
	}
	// An ended context returns its own error before any temporary I/O.
	if err := ctx.Err(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(t.TempDir, ".import-"+snapshotID+"-*.tar")
	if err != nil {
		return localFSError(err)
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	var archive io.Writer = tmp
	if t.archiveWriter != nil {
		archive = t.archiveWriter(tmp)
	}
	for _, p := range parts {
		if err := ctx.Err(); err != nil {
			return err
		}
		url, err := t.partURL(ctx, snapshotID, ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_DOWNLOAD, p.GetPartNumber())
		if err != nil {
			return err
		}
		if err := t.get(ctx, url, archive, p); err != nil {
			return fmt.Errorf("snapxfer: download part %d: %w", p.GetPartNumber(), err)
		}
		t.Logger.Info("snapshot import progress", "snapshot_id", snapshotID, "part_number", p.GetPartNumber(), "part_count", len(parts))
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return localFSError(err)
	}
	syncFile := t.syncImportFile
	if syncFile == nil {
		syncFile = (*os.File).Sync
	}
	return t.importArchive(ctx, snapshotID, contentDir, tmp, func(ctx context.Context, archive io.Reader, dir string) error {
		return fsutil.ReadTarWithFileSync(ctx, archive, dir, syncFile)
	})
}

func (t *Transfer) importArchive(ctx context.Context, snapshotID, contentDir string, archive io.Reader, extract func(context.Context, io.Reader, string) error) error {
	staging := contentDir + ".importing"
	if err := fsutil.RemoveAll(staging); err != nil {
		return fmt.Errorf("snapxfer: remove stale import staging: %w", localFSError(err))
	}
	renamed := false
	defer func() {
		if !renamed {
			if err := fsutil.RemoveAll(staging); err != nil {
				t.Logger.Error("snapshot import staging cleanup failed", "snapshot_id", snapshotID, "error", err)
			}
		}
	}()
	if err := fsutil.MkdirAllWithOwnerAccess(staging, 0o700); err != nil {
		return localFSError(err)
	}
	if err := extract(ctx, archive, staging); err != nil {
		if errors.Is(err, fsutil.ErrTarRootPanic) || isFilesystemError(err) {
			err = localFSError(err)
		}
		return fmt.Errorf("snapxfer: extract snapshot: %w", err)
	}
	if t.afterExtract != nil {
		t.afterExtract()
	}
	// The last checkpoint before the content becomes visible.
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(staging, contentDir); err != nil {
		return localFSError(err)
	}
	renamed = true
	return nil
}

// get downloads one part into the end of dst. It streams at most size+1
// bytes through a SHA-256, so a part that is longer than its size is
// noticed without being stored whole, and then it checks the byte count and
// the digest against part. Bytes of a failed part stay in dst; the caller
// discards the whole archive on error.
func (t *Transfer) get(ctx context.Context, url string, dst io.Writer, part *ownsandv1.SnapshotPart) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return errors.New("invalid signed URL")
	}
	resp, err := t.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("download request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download returned HTTP %d", resp.StatusCode)
	}
	size := part.GetSizeBytes()
	if resp.ContentLength >= 0 && resp.ContentLength != size {
		return fmt.Errorf("part %d does not match its size and SHA-256", part.GetPartNumber())
	}
	hash := sha256.New()
	body := &readErrorTracker{r: io.LimitReader(resp.Body, size+1)}
	out := &writeErrorTracker{w: io.MultiWriter(dst, hash)}
	n, err := fsutil.CopyContext(ctx, out, body)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if out.err != nil {
			// The copy writes the bytes of a read that also failed, so a body
			// error can be remembered while the write to the local archive
			// is what ended the copy. The local failure then takes precedence.
			return localFSError(err)
		}
		if body.err != nil {
			// The error text of net/http may contain the URL; do not wrap it.
			return errors.New("download interrupted")
		}
		// Neither the body nor the write reported the error, so it is local.
		return localFSError(err)
	}
	if n != size || !bytes.Equal(hash.Sum(nil), part.GetSha256()) {
		return fmt.Errorf("part %d does not match its size and SHA-256", part.GetPartNumber())
	}
	return nil
}

// writeErrorTracker remembers the error of a write to the local archive, so a
// failed copy tells the write that ended it from a read error that the same
// copy also saw.
type writeErrorTracker struct {
	w   io.Writer
	err error
}

func (t *writeErrorTracker) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	if err != nil {
		t.err = err
	}
	return n, err
}

// readErrorTracker remembers a read error of the network body, so a failed
// copy tells a download error (whose text is not passed on) from an error
// of the local file.
type readErrorTracker struct {
	r   io.Reader
	err error
}

func (t *readErrorTracker) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && err != io.EOF {
		t.err = err
	}
	return n, err
}
