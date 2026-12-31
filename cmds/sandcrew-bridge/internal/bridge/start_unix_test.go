// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package bridge

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"syscall"
	"testing"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/install"
)

// TestStartFailsOnANamedPipeAtTheCodexCredentialPath covers a named pipe
// with no writer at codex-home/auth.json. Opening it blocks without a
// context, so the check must report CREDENTIAL_MISSING before the credential
// watcher, the installer or the adapter launcher touches the path.
func TestStartFailsOnANamedPipeAtTheCodexCredentialPath(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness, start *sandcrewv1.BridgeStartConfig) {
		start.Vendor = sandcrewv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
		start.CredentialKind = sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON
		h.cfg.Environ = []string{"PATH=/usr/bin"}
		dir := filepath.Join(h.stateDir, "codex-home")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			h.t.Fatal(err)
		}
		if err := syscall.Mkfifo(filepath.Join(dir, "auth.json"), 0o600); err != nil {
			h.t.Fatal(err)
		}
	})
	var installs atomic.Int32
	inner := h.cfg.Install
	h.cfg.Install = func(ctx context.Context, vendor sandcrewv1.AgentVendor) (install.Result, error) {
		installs.Add(1)
		return inner(ctx, vendor)
	}
	h.run()
	// No stop signal: the bridge must end by itself, not by the deadline of
	// the harness wait.
	if code := h.wait(); code != ExitStartFailed {
		t.Fatalf("exit code %d, want %d", code, ExitStartFailed)
	}
	events := h.events()
	if got := kinds(events); !slices.Equal(got, []string{"hello", "session_state", "bridge_error"}) {
		t.Fatalf("events %v", got)
	}
	if k := events[2].GetBridgeError().GetKind(); k != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_MISSING {
		t.Fatalf("bridge_error kind %s, want CREDENTIAL_MISSING", k)
	}
	if n := installs.Load(); n != 0 {
		t.Fatalf("installer called %d times, want 0", n)
	}
	if len(h.launches) != 0 {
		t.Fatalf("adapter launched %d times, want 0", len(h.launches))
	}
	h.checkLog()
}
