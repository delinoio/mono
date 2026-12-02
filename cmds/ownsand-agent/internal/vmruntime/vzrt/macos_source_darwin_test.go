// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestMacOSBaseImageGenerationWithNativeCopies(t *testing.T) {
	testMacOSBaseImageGeneration(t, copyFile)
}

func TestMacOSBaseImageRecoversLinkedStorageWithNativeCopies(t *testing.T) {
	testMacOSBaseImageRejectsLinkedStorage(t, func(ctx context.Context, src, dst string) error {
		clone := func(src, dst string, flags int) error {
			err := unix.Clonefile(src, dst, flags)
			t.Logf("clonefile %s: %v", filepath.Base(src), err)
			return err
		}
		if err := copyFileWithClone(ctx, src, dst, clone); err != nil {
			return err
		}
		if filepath.Base(dst) == diskFile {
			return growFile(dst, 2<<30)
		}
		return nil
	})
}

func TestMacOSRuntimeRejectsLinkedBaseStorage(t *testing.T) {
	if !macOSGuestsSupported {
		t.Skip("macOS guests need an Apple silicon Mac")
	}
	const incomplete = "the macOS base image is incomplete; build it again"
	for _, name := range []string{images.MacOSDisk, images.MacOSAuxStorage} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			base := filepath.Join(root, images.MacOSDir)
			writeMacOSGeneration(t, base, "A", 1, 2048, 1)
			linkMacOSStorage(t, base, name)
			rt, err := New(Options{MacOSImage: base})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := rt.Close(); err != nil {
					t.Error(err)
				}
			})

			caps := rt.Capabilities(t.Context())
			if slices.Contains(caps.BaseImages, ownsandv1.BaseImage_BASE_IMAGE_MACOS) || len(caps.MacOSHardwareModels) != 0 {
				t.Fatal("capabilities advertised the incomplete base image")
			}
			check := slices.IndexFunc(caps.Checks, func(c *ownsandv1.HypervisorCheck) bool {
				return c.GetCheckId() == checkMacOSImage
			})
			if check < 0 || caps.Checks[check].GetPassed() || caps.Checks[check].GetDetail() != incomplete {
				t.Fatalf("capabilities did not report an incomplete macOS image: %v", caps.Checks)
			}

			vm, err := rt.Create(t.Context(), vmruntime.Spec{
				SandboxID: "linked-base",
				Dir:       filepath.Join(root, "sandbox"),
				GuestOS:   ownsandv1.GuestOs_GUEST_OS_MACOS,
				Resources: &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 2048, DiskGib: 1},
			})
			if vm != nil || !errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), incomplete) {
				t.Fatalf("create = %v, %v, want incomplete image precondition", vm, err)
			}
		})
	}
}

func newMacOSProbeRuntime(t *testing.T, base string) *Runtime {
	t.Helper()
	created, err := New(Options{MacOSImage: base})
	if err != nil {
		t.Fatal(err)
	}
	rt, ok := created.(*Runtime)
	if !ok {
		t.Fatalf("New returned %T, want *Runtime", created)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	})
	return rt
}

// TestMacOSImageProbeReadsStableGeneration covers the macOS image probe at
// the states an image install passes through. The test writes the marker "A"
// as the hardware model, which no Mac supports, so a coherent read reports the
// unsupported-model detail instead of the not-built or incomplete detail.
func TestMacOSImageProbeReadsStableGeneration(t *testing.T) {
	if !macOSGuestsSupported {
		t.Skip("macOS guests need an Apple silicon Mac")
	}
	const (
		notBuilt    = "the macOS base image is not built; run `ownsand-agent image build`"
		incomplete  = "the macOS base image is incomplete; build it again"
		noModel     = "the macOS base image has no hardware model; build it again"
		unsupported = "this Mac does not support the hardware model of the macOS base image"
	)
	tests := []struct {
		name  string
		setup func(t *testing.T, base string)
		ctx   func(t *testing.T) context.Context
		want  string
		// state is the expected probe state; the zero value is ProbePresent,
		// so every case names it.
		state images.ProbeState
	}{
		{name: "missing", setup: func(*testing.T, string) {}, want: notBuilt, state: images.ProbeAbsent},
		{name: "installed generation", setup: func(t *testing.T, base string) {
			writeMacOSGeneration(t, base, "A", 1, 2048, 1)
		}, want: unsupported, state: images.ProbeAbsent},
		{name: "interrupted install restores the backup", setup: func(t *testing.T, base string) {
			writeMacOSGeneration(t, images.OldDir(base), "A", 1, 2048, 1)
		}, want: unsupported, state: images.ProbeAbsent},
		{name: "incomplete storage", setup: func(t *testing.T, base string) {
			writeMacOSGeneration(t, base, "A", 1, 2048, 1)
			if err := os.Remove(filepath.Join(base, images.MacOSAuxStorage)); err != nil {
				t.Fatal(err)
			}
		}, want: incomplete, state: images.ProbeAbsent},
		{name: "missing hardware model", setup: func(t *testing.T, base string) {
			writeMacOSGeneration(t, base, "A", 1, 2048, 1)
			if err := os.Remove(filepath.Join(base, images.MacOSHardwareModel)); err != nil {
				t.Fatal(err)
			}
		}, want: noModel, state: images.ProbeAbsent},
		{name: "canceled", setup: func(t *testing.T, base string) {
			writeMacOSGeneration(t, base, "A", 1, 2048, 1)
		}, ctx: func(t *testing.T) context.Context {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			return ctx
		}, want: "the macOS base image was not sampled", state: images.ProbeDeferred},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base := filepath.Join(t.TempDir(), images.MacOSDir)
			tc.setup(t, base)
			ctx := t.Context()
			if tc.ctx != nil {
				ctx = tc.ctx(t)
			}
			got := newMacOSProbeRuntime(t, base).macOSImage(ctx)
			if got.state != tc.state || got.model != nil || !strings.HasPrefix(got.detail, tc.want) {
				t.Fatalf("macOSImage = %+v, want state %v, no model and detail %q", got, tc.state, tc.want)
			}
		})
	}
}
