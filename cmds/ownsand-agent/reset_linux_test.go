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
	if *calls != 1 || out.Len() != 0 || !strings.Contains(errb.String(), "sandbox sb1") ||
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
}
