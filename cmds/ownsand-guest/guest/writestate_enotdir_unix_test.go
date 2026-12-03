// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// startPartialWriteInDir starts an unfinished write below dir and returns the
// request.
func startPartialWriteInDir(t *testing.T, h *harness, dir string) *ownsandv1.WriteFileRequest {
	t.Helper()
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return writePartialTo(t, h, filepath.Join(dir, "f"))
}

// replaceDirWithFile removes dir with everything below it and puts a regular
// file with the given content at its path, so every lookup below dir fails
// with ENOTDIR.
func replaceDirWithFile(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertRegularFile(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("file %q %v", got, err)
	}
}

// A destination directory that became a regular file makes the staging and
// reservation paths unreachable with ENOTDIR. The record is retired at the
// restart, and the regular file keeps its bytes.
func TestWriteRecoveryRetiresRecordBelowRegularFileAtStartup(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	releaseOnCleanup(t, h)
	dir := filepath.Join(t.TempDir(), "d")
	startPartialWriteInDir(t, h, dir)
	if got := recordFiles(t, h); len(got) != 1 {
		t.Fatalf("records after the first chunk: %v", got)
	}
	releaseWriteFiles(h)
	replaceDirWithFile(t, dir, "regular")

	h2 := restart(t, h, nil)
	if got := recordFiles(t, h2); len(got) != 0 {
		t.Fatalf("record kept below a regular file: %v", got)
	}
	assertRegularFile(t, dir, "regular")
}

// The replacement can also happen after the restart. The expiry sweep then
// retires the recovered record.
func TestWriteExpiryRetiresRecordBelowRegularFile(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	releaseOnCleanup(t, h)
	dir := filepath.Join(t.TempDir(), "d")
	req := startPartialWriteInDir(t, h, dir)
	releaseWriteFiles(h)

	h2 := restart(t, h, nil)
	if got := recordFiles(t, h2); len(got) != 1 {
		t.Fatalf("records after restart: %v", got)
	}
	replaceDirWithFile(t, dir, "regular")

	h2.clock.Advance(16 * time.Minute)
	h2.srv.Sweep()
	if got := recordFiles(t, h2); len(got) != 0 {
		t.Fatalf("record kept below a regular file after expiry: %v", got)
	}
	assertRegularFile(t, dir, "regular")
	if _, errd := h2.write(req); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("write after expiry: %v", errd)
	}
}

func TestIsAbsentErrorKeepsTransientErrors(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, below := os.Lstat(filepath.Join(file, "x"))
	_, missing := os.Lstat(filepath.Join(t.TempDir(), "missing"))
	if !isAbsentError(below) || !isAbsentError(missing) {
		t.Fatalf("absence not detected: %v %v", below, missing)
	}
	if isAbsentError(nil) || isAbsentError(os.ErrPermission) {
		t.Fatal("a transient error or no error counted as absence")
	}
}
