// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestMacOSDeferredProbeKeepsMarkerWithoutEntitlement checks that a macOS image
// probe that a publication lock defers stays marked as deferred when the
// entitlement check fails. The Go test binary carries no virtualization
// entitlement, so the real inspection fails.
func TestMacOSDeferredProbeKeepsMarkerWithoutEntitlement(t *testing.T) {
	t.Parallel()
	if !macOSGuestsSupported {
		t.Skip("macOS guests need an Apple silicon Mac")
	}
	base := filepath.Join(t.TempDir(), images.MacOSDir)
	writeMacOSGeneration(t, base, "A", 1, 2048, 1)
	// Hold the publication lock of the image like an install does.
	lock, err := os.OpenFile(base+".publication.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := lock.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	rt := newMacOSProbeRuntime(t, base)
	check := func(checks []*ownsandv1.HypervisorCheck, id string) *ownsandv1.HypervisorCheck {
		t.Helper()
		i := slices.IndexFunc(checks, func(c *ownsandv1.HypervisorCheck) bool { return c.GetCheckId() == id })
		if i < 0 {
			t.Fatalf("no %s check in %v", id, checks)
		}
		return checks[i]
	}

	caps := rt.Capabilities(t.Context())
	if check(caps.Checks, checkEntitlement).GetPassed() {
		t.Skip("the test binary is signed with the virtualization entitlement")
	}
	if len(caps.Deferred) != 1 || caps.Deferred[0].BaseImage != ownsandv1.BaseImage_BASE_IMAGE_MACOS ||
		caps.Deferred[0].CheckID != checkMacOSImage || !errors.Is(caps.Deferred[0].Cause, images.ErrLocked) {
		t.Errorf("deferred = %+v, want the locked macOS base image", caps.Deferred)
	}
	if len(caps.GuestOSes) != 0 || len(caps.BaseImages) != 0 || caps.MacOSGuestsSupported || len(caps.MacOSHardwareModels) != 0 {
		t.Errorf("capabilities without the entitlement offered a guest or image: %+v", caps)
	}
	if got := check(caps.Checks, checkMacOSImage); got.GetPassed() || !strings.HasPrefix(got.GetDetail(), "the macOS base image was not checked") {
		t.Errorf("macOS image check = %v, want the deferred detail", got)
	}

	// The install ends: the probe completes and reports what it observes.
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	caps = rt.Capabilities(t.Context())
	if len(caps.Deferred) != 0 {
		t.Errorf("a completed probe stayed deferred: %+v", caps.Deferred)
	}
	const unsupported = "this Mac does not support the hardware model of the macOS base image"
	if got := check(caps.Checks, checkMacOSImage); got.GetPassed() || got.GetDetail() != unsupported {
		t.Errorf("macOS image check = %v, want %q", got, unsupported)
	}
}
