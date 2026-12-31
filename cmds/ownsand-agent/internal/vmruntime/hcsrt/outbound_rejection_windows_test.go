// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"log/slog"
	"runtime"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/hcsrt"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestRuntimeRejectsOutboundWindowsCreate runs the OUTBOUND check of the
// Windows guest integration test against the real runtime. The rejection comes
// before any Hyper-V call, so it needs no elevation and no image.
func TestRuntimeRejectsOutboundWindowsCreate(t *testing.T) {
	t.Parallel()
	if runtime.GOARCH != "amd64" {
		t.Skip("Windows guests need an x64 host")
	}
	vmsDir := t.TempDir()
	rt, err := hcsrt.New(hcsrt.Options{VMsDir: vmsDir, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	closeRuntimeAtCleanup(t, rt)
	resources := &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 4096, DiskGib: 64}
	if err := checkOutboundWindowsCreate(t.Context(), rt, vmsDir, resources); err != nil {
		t.Fatal(err)
	}
}
