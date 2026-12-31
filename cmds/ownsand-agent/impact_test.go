// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestImpactDoesNotCreateMissingState(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "unused")
	var out, errOut bytes.Buffer
	if code := run([]string{"impact", "--state-dir", path}, nil, &out, &errOut); code != exitOK || out.String() != `{"sandboxes":0,"snapshots":0,"images":0,"sandbox_ids":[]}`+"\n" {
		t.Fatalf("impact: %d stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("impact changed the state directory")
	}
}
