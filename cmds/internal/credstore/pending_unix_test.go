// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package credstore

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A pending entry that is not a regular file cannot be read as a publication
// record. The scan rejects it instead of blocking on it.
func TestPendingPublicationsRejectsNonRegularPendingFile(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	path := filepath.Join(s.Dir, pendingPrefix+"00000000000000000000-blocked"+pendingSuffix)
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := s.PendingPublicationsUntil(t.Context(), time.Now().Add(time.Second))
	if err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("pending scan error = %v, want a non-regular file error", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("pending scan took %s, want it not to block on the named pipe", elapsed)
	}
}
