// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

// observeLocalWipe returns a host clean-up observation that records, at the
// moment of the clean-up call, whether the local data of the reset is already
// gone: the marker, the VM directory (which holds the launch record) and its
// launch record. The clean-up must run after the local reset.
func observeLocalWipe(t *testing.T, dir, record string) func() {
	t.Helper()
	return func() {
		t.Helper()
		for _, path := range []string{filepath.Join(dir, "marker"), filepath.Join(dir, store.VMsDir), record} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("host cleanup ran before the local reset removed %s: %v", path, err)
			}
		}
	}
}

func TestResetPreservesStateWhenLaunchRecordCannotBeVerified(t *testing.T) {
	dir := enrolledStateDir(t)
	t.Setenv(config.EnvRuntime, "firecracker")
	calls := stubCleanupHost(t, nil)
	record := filepath.Join(dir, store.VMsDir, "sb1", "launch.json")
	if err := os.MkdirAll(filepath.Dir(record), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	if code := run([]string{"reset", "--yes"}, nil, &out, &errb); code != exitError {
		t.Fatalf("reset exit %d, stderr %q", code, errb.String())
	}
	// An unconfirmed stop may leave a VM running, so reset must not delete
	// its tap device or firewall rules.
	if *calls != 0 || out.Len() != 0 || !strings.Contains(errb.String(), "sandbox sb1") ||
		!strings.Contains(errb.String(), "run reset again") {
		t.Fatalf("host cleanup calls %d, stdout %q, stderr %q", *calls, out.String(), errb.String())
	}
	if data, err := os.ReadFile(record); err != nil || string(data) != "damaged" {
		t.Fatalf("launch record after failure: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "marker")); err != nil {
		t.Fatalf("local state after failure: %v", err)
	}
	// A missing record gives reset no process ownership proof. A retry can
	// clear the rest of the layout after the damaged record is removed.
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	errb.Reset()
	if code := run([]string{"reset", "--yes"}, nil, &out, &errb); code != exitOK {
		t.Fatalf("retry exit %d, stderr %q", code, errb.String())
	}
	if _, err := os.Stat(filepath.Join(dir, store.VMsDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("VM directory after retry: %v", err)
	}
	assertEntriesGone(t, dir, "marker")
	if *calls != 1 {
		t.Fatalf("host cleanup calls after the retry: %d, want 1", *calls)
	}
}

// writeStaleLaunchRecord writes a well-formed launch record of an earlier
// boot, which reset can verify and delete without a process to stop.
func writeStaleLaunchRecord(t *testing.T, dir, id string) string {
	t.Helper()
	vmDir := filepath.Join(dir, store.VMsDir, id)
	if err := os.MkdirAll(vmDir, 0o700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(vmDir, "launch.json")
	raw := `{"version":1,"sandbox_id":"` + id + `","pid":4242,"boot_id":"earlier-boot","start_time":1}`
	if err := os.WriteFile(record, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return record
}

// A verified stop (here a record of an earlier boot) lets reset delete the
// local data and then run the host cleanup once.
func TestResetRunsHostCleanupAfterVerifiedStop(t *testing.T) {
	dir := enrolledStateDir(t)
	t.Setenv(config.EnvRuntime, "firecracker")
	record := writeStaleLaunchRecord(t, dir, "sb1")
	calls := stubCleanupHostObserving(t, nil, observeLocalWipe(t, dir, record))

	var out, errb bytes.Buffer
	if code := run([]string{"reset", "--yes"}, nil, &out, &errb); code != exitOK {
		t.Fatalf("reset exit %d, stderr %q", code, errb.String())
	}
	if *calls != 1 || !strings.Contains(out.String(), "Local agent data deleted") {
		t.Fatalf("host cleanup calls %d, stdout %q, stderr %q", *calls, out.String(), errb.String())
	}
	if _, err := os.Stat(filepath.Join(dir, store.VMsDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("VM directory after reset: %v", err)
	}
	assertEntriesGone(t, dir, "marker")
}

// A failed host cleanup after a verified stop still deletes the local data
// and makes reset exit 1.
func TestResetHostFailureAfterVerifiedStopStillDeletesLocalData(t *testing.T) {
	dir := enrolledStateDir(t)
	t.Setenv(config.EnvRuntime, "firecracker")
	record := writeStaleLaunchRecord(t, dir, "sb1")
	calls := stubCleanupHostObserving(t, errors.New("nft: operation not permitted"), observeLocalWipe(t, dir, record))

	var out, errb bytes.Buffer
	if code := run([]string{"reset", "--yes"}, nil, &out, &errb); code != exitError {
		t.Fatalf("reset exit %d, stderr %q", code, errb.String())
	}
	if *calls != 1 || !strings.Contains(errb.String(), "operation not permitted") {
		t.Fatalf("host cleanup calls %d, stderr %q", *calls, errb.String())
	}
	if _, err := os.Stat(filepath.Join(dir, store.VMsDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("VM directory after reset: %v", err)
	}
	assertEntriesGone(t, dir, "marker")
}
