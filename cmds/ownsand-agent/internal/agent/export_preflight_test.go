// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"bytes"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestSnapshotExportRefusesInsufficientDisk(t *testing.T) {
	t.Parallel()
	var free atomic.Int64
	free.Store(1 << 30)
	f := newImportFixtureWith(t, nil, func(o *Options) {
		o.FreeDisk = func() (int64, error) { return free.Load(), nil }
	})
	id := f.snap.GetSnapshotId()
	dir, err := f.h.st.SnapshotDir(id)
	if err != nil {
		t.Fatal(err)
	}
	// Use a small ordinary file and bound the reported free space.
	if err := os.WriteFile(filepath.Join(dir, "content", "disk.img"), bytes.Repeat([]byte{1}, 16<<10), 0o600); err != nil {
		t.Fatal(err)
	}

	free.Store(8 << 10)
	position := f.h.cp.Received()
	res := f.h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ExportSnapshot{
		ExportSnapshot: &ownsandv1.ExportSnapshotCommand{SnapshotId: id, PartSizeBytes: 4096},
	}})
	detail := res.GetError()
	if detail.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED ||
		detail.GetMessage() != "not enough free disk space for the snapshot export" {
		t.Fatalf("export error = %v, want path-free RESOURCE_EXHAUSTED", detail)
	}
	env, _ := f.h.cp.WaitFor(0, position, func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSignedUrlRequest().GetSnapshotId() == id
	})
	if env != nil {
		t.Fatal("refused export requested a signed URL")
	}
	archives, err := matchDirEntries(f.h.st.Path(store.SnapshotsDir), ".export-*.tar")
	if err != nil || len(archives) != 0 {
		t.Fatalf("temporary archives after refusal = %v, %v", archives, err)
	}
}
