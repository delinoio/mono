// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFileReadZeroByteFileSendsNoChunk checks that the relay fake follows the
// file transfer contract for an empty file: no FileChunk before the end event.
func TestFileReadZeroByteFileSendsNoChunk(t *testing.T) {
	t.Parallel()
	r := newRunner(t)
	const guestPath = "/tmp/empty"
	r.f.files[guestPath] = []byte{}
	to := filepath.Join(t.TempDir(), "out")
	if res := r.run("file", "read", "--to", to, r.f.sb, guestPath); res.code != 0 {
		t.Fatalf("read zero-byte file: %+v", res)
	}
	if data, err := os.ReadFile(to); err != nil || len(data) != 0 {
		t.Fatalf("destination contents = %q, %v; want empty", data, err)
	}
	r.f.mu.Lock()
	chunks := r.f.readChunks[guestPath]
	r.f.mu.Unlock()
	if len(chunks) != 0 {
		t.Fatalf("zero-byte file sent chunks %+v, want none", chunks)
	}
}
