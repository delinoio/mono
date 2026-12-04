// SPDX-License-Identifier: FSL-1.1-ALv2

package unavailable

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

func TestDeleteConfirmsAbsentRuntimeFiles(t *testing.T) {
	t.Parallel()
	vms := t.TempDir()
	if err := os.Mkdir(filepath.Join(vms, "present"), 0o700); err != nil {
		t.Fatal(err)
	}
	// A plain file also counts as remaining runtime state.
	if err := os.WriteFile(filepath.Join(vms, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := New(config.RuntimeKindVirtualization, "check", "no cgo", vms)
	ctx := context.Background()

	if err := r.Delete(ctx, "absent"); err != nil {
		t.Fatalf("Delete of a sandbox without files = %v, want nil", err)
	}
	for _, id := range []string{"present", "file", "", "..", "a/b"} {
		err := r.Delete(ctx, id)
		if !errors.Is(err, vmruntime.ErrUnsupported) {
			t.Fatalf("Delete(%q) = %v, want an error that wraps ErrUnsupported", id, err)
		}
	}
	if _, err := os.Stat(filepath.Join(vms, "present")); err != nil {
		t.Fatalf("Delete removed the files: %v", err)
	}
}

func TestDeleteWithoutRuntimeDirectoryOrWithMissingVMsDir(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if err := New(config.RuntimeKindVirtualization, "check", "no cgo", "").Delete(ctx, "id"); err != nil {
		t.Fatalf("Delete without a runtime directory = %v, want nil", err)
	}
	missing := filepath.Join(t.TempDir(), "never-created")
	if err := New(config.RuntimeKindVirtualization, "check", "no cgo", missing).Delete(ctx, "id"); err != nil {
		t.Fatalf("Delete with a missing VMs directory = %v, want nil", err)
	}
}

func TestCapabilitiesAndCreateStayUnavailable(t *testing.T) {
	t.Parallel()
	r := New(config.RuntimeKindVirtualization, "check", "no cgo", t.TempDir())
	caps := r.Capabilities(context.Background())
	if len(caps.Checks) != 1 || caps.Checks[0].GetCheckId() != "check" || caps.Checks[0].GetPassed() {
		t.Fatalf("capabilities = %v", caps)
	}
	if _, err := r.Create(context.Background(), vmruntime.Spec{}); !errors.Is(err, vmruntime.ErrUnsupported) {
		t.Fatalf("Create = %v", err)
	}
}
