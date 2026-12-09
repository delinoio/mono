// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// fatalRecorder stands in for a test so a test can observe that a helper
// called Fatalf. Fatalf records the call and ends the calling goroutine, like
// the real testing.T.
type fatalRecorder struct {
	testing.TB
	fatal bool
}

func (r *fatalRecorder) Helper() {}

func (r *fatalRecorder) Fatalf(string, ...any) {
	r.fatal = true
	runtime.Goexit()
}

// TestExistsDistinguishesPresentMissingAndLookupError pins the three outcomes
// of the exists test helper: present is true, not-exist is false, and any
// other lookup error is fatal instead of being read as "absent".
func TestExistsDistinguishesPresentMissingAndLookupError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	present := filepath.Join(dir, "present")
	if err := os.WriteFile(present, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !exists(t, present) {
		t.Fatal("exists reported an existing path as missing")
	}
	if exists(t, filepath.Join(dir, "missing")) {
		t.Fatal("exists reported a missing path as present")
	}

	// A path component that is a regular file makes lstat fail with ENOTDIR on
	// Unix, which is a lookup error other than ErrNotExist.
	through := filepath.Join(present, "child")
	if _, err := os.Lstat(through); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Skipf("platform does not report a non-not-exist error through a file: %v", err)
	}
	rec := &fatalRecorder{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		exists(rec, through)
	}()
	<-done
	if !rec.fatal {
		t.Fatal("exists did not fail the test on a non-not-exist lookup error")
	}
}
