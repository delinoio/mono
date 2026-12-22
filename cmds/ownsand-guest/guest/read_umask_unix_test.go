// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package guest

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"golang.org/x/sys/unix"
)

// TestReadSnapshotUnderRestrictiveUmask runs a read under umask 0200 and 0400
// and under an ordinary umask. Under 0200 the snapshot directory would lose
// owner write access, and under 0400 the snapshot file would lose owner read
// access, so the read could not create or reopen its snapshot. The read_id
// marker has the same risk: under 0200 the helper could not reopen it to record
// that the call ended. The test also restarts the helper on that marker. The subprocess
// isolates the process-wide umask from the other tests; it runs as the user of
// the test process (an unprivileged user in CI, where the missing owner bits
// would fail the read; the mode checks hold for any user).
func TestReadSnapshotUnderRestrictiveUmask(t *testing.T) {
	t.Parallel()
	const (
		umaskEnv = "OWNSAND_READ_UMASK_TEST_UMASK"
		rootEnv  = "OWNSAND_READ_UMASK_TEST_ROOT"
		// readUmaskChildMarker is a positional test-binary argument, placed
		// after "--", that only the subprocess below receives. The environment
		// is not a safe switch: an inherited variable would run a case in the
		// main test process and change its process-wide umask while other
		// parallel tests run. The marker is checked before any child setting
		// is read from the environment.
		readUmaskChildMarker = "ownsand-guest-test-read-umask-child"
	)
	if args := flag.Args(); len(args) != 1 || args[0] != readUmaskChildMarker {
		for _, umask := range []string{"0022", "0200", "0400"} {
			t.Run("umask "+umask, func(t *testing.T) {
				t.Parallel()
				cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestReadSnapshotUnderRestrictiveUmask$", "-test.v", "--", readUmaskChildMarker)
				cmd.Env = append(os.Environ(), umaskEnv+"="+umask, rootEnv+"="+t.TempDir())
				output, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("read under umask %s: %v\n%s", umask, err, output)
				}
				t.Logf("%s", output)
			})
		}
		return
	}

	umask, err := strconv.ParseUint(os.Getenv(umaskEnv), 8, 32)
	if err != nil {
		t.Fatal(err)
	}
	root := os.Getenv(rootEnv)
	// Create every path that the test itself needs before the umask applies.
	src := filepath.Join(root, "data")
	const content = "restrictive umask payload"
	if err := os.WriteFile(src, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, "missing", "state")
	h := func() *harness {
		defer unix.Umask(unix.Umask(int(umask)))
		return newHarness(t, func(cfg *Config) { cfg.StateDir = state })
	}()
	// Keep the umask for the read as well: the snapshot file is created lazily.
	defer unix.Umask(unix.Umask(int(umask)))
	req := readReq(t, src)
	requireReadPayload(t, h, req, content)

	requireMode := func(path string, want os.FileMode) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Fatalf("%s mode = %04o, want %04o", filepath.Base(path), got, want)
		}
	}
	requireMode(h.srv.reads.dir, 0o700)
	files := filesUnder(t, h.srv.reads.dir)
	if len(files) != 1 {
		t.Fatalf("snapshot files: %v, want exactly one", files)
	}
	requireMode(files[0], 0o600)
	// The end of the call records the idle state in the marker, which needs a
	// writable reopen of the file.
	requireIdleMarker := func(h *harness) {
		t.Helper()
		h.waitReadCallsEnded(req.GetReadId())
		waitMarkerQuiet(t, h.srv.reads)
		path := h.srv.reads.readIDMarker(req.GetReadId())
		requireMode(path, 0o600)
		requireMarkerState(t, h.srv.reads, req.GetReadId(), markerStateIdle)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := info.ModTime(), h.clock.Now(); !got.Equal(want) {
			t.Fatalf("marker time = %v, want the call end %v", got, want)
		}
	}
	requireIdleMarker(h)
	// A retry of the read_id reopens the retained snapshot, and its end records
	// a new time in the marker.
	h.clock.Advance(time.Minute)
	requireReadPayload(t, h, req, content)
	requireIdleMarker(h)

	// A restarted helper keeps the marker: the read_id aborts until the
	// inherited retention passes, and then starts a fresh snapshot.
	if err := h.srv.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := newHarness(t, func(cfg *Config) { cfg.StateDir = state })
	data, _, got := restarted.readAll(req)
	if got.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || len(data) != 0 {
		t.Fatalf("resume after restart: data %q, error %v, want aborted", data, got)
	}
	restarted.waitReadCallsEnded(req.GetReadId())
	waitMarkerQuiet(t, restarted.srv.reads)
	restarted.clock.Advance(inheritedMarkerRetention)
	restarted.srv.Sweep()
	requireMarker(t, restarted.srv.reads, req.GetReadId(), false)
	requireReadPayload(t, restarted, req, content)
	requireIdleMarker(restarted)
}
