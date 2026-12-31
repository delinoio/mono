// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// TestRestoreRejectsEmptyMachineID checks that an empty machine identifier file
// fails both restore paths with an ordinary error before any native binding
// runs. The incomplete Runtime and nil VM cannot reach native configuration,
// so a missing check would panic or fail on a different error.
func TestRestoreRejectsEmptyMachineID(t *testing.T) {
	t.Parallel()
	r := &Runtime{}
	for _, tc := range []struct {
		name    string
		file    string
		restore func(context.Context, *vm, vmruntime.Spec) error
	}{
		{name: "linux guest", file: snapMachineID, restore: r.restoreMemory},
		{name: "macos guest", file: images.MacOSMachineID, restore: r.restoreMacOS},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tc.file), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			spec := vmruntime.Spec{}
			spec.Snapshot = &vmruntime.SnapshotSource{Dir: dir}
			err := tc.restore(t.Context(), nil, spec)
			if err == nil || !strings.Contains(err.Error(), "machine identifier") {
				t.Fatalf("restore with an empty machine identifier = %v, want a machine identifier error", err)
			}

			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err := tc.restore(ctx, nil, spec); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled restore = %v, want context.Canceled", err)
			}
		})
	}
}
