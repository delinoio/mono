// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestParseGuestOS(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]ownsandv1.GuestOs{
		"macos":   ownsandv1.GuestOs_GUEST_OS_MACOS,
		"windows": ownsandv1.GuestOs_GUEST_OS_WINDOWS,
	} {
		if got, err := ParseGuestOS(in); err != nil || got != want {
			t.Fatalf("ParseGuestOS(%q) = %v %v", in, got, err)
		}
	}
	if _, err := ParseGuestOS("linux"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("linux: %v", err)
	}
	if _, err := ParseGuestOS("plan9"); err == nil || errors.Is(err, ErrUnsupported) {
		t.Fatalf("unknown guest OS: %v", err)
	}

	// The empty input resolves per host: the host guest OS and no error where
	// the host can build images, and an unspecified guest OS with
	// ErrUnsupported elsewhere. Both values are checked independently, so a
	// wrong value fails even when the other one is right.
	var (
		wantOS          ownsandv1.GuestOs
		wantUnsupported bool
	)
	switch runtime.GOOS {
	case "darwin":
		wantOS = ownsandv1.GuestOs_GUEST_OS_MACOS
	case "windows":
		wantOS = ownsandv1.GuestOs_GUEST_OS_WINDOWS
	default:
		wantOS = ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED
		wantUnsupported = true
	}
	got, err := ParseGuestOS("")
	gotUnsupported := errors.Is(err, ErrUnsupported)
	if got != wantOS || gotUnsupported != wantUnsupported || (err != nil) != wantUnsupported {
		t.Fatalf("ParseGuestOS(\"\") on %s = (%v, unsupported=%t, err=nil:%t); want (%v, unsupported=%t, err=nil:%t)",
			runtime.GOOS, got, gotUnsupported, err == nil, wantOS, wantUnsupported, !wantUnsupported)
	}
}

// minimalWindowsAMD64PE is the smallest image that checkWindowsAMD64 accepts
// as an amd64 executable: an MZ header whose e_lfanew (offset 0x3c) points at
// 0x40, the "PE\0\0" signature, and a COFF file header with machine 0x8664,
// the IMAGE_FILE_EXECUTABLE_IMAGE flag and a 240-byte PE32+ optional header
// (magic 0x20b) and no sections.
func minimalWindowsAMD64PE() []byte {
	b := make([]byte, 0x40+4+20+240+16)
	b[0], b[1] = 'M', 'Z'
	b[0x3c] = 0x40
	copy(b[0x40:], "PE\x00\x00")
	b[0x44], b[0x45] = 0x64, 0x86 // IMAGE_FILE_MACHINE_AMD64, little endian
	b[0x54], b[0x55] = 0xf0, 0x00 // SizeOfOptionalHeader
	b[0x56] = 0x02                // IMAGE_FILE_EXECUTABLE_IMAGE
	b[0x58], b[0x59] = 0x0b, 0x02 // PE32+ optional header magic
	b[0x58+108] = 16              // NumberOfRvaAndSizes
	return b
}

// TestBuildChecksTheGuestBinary runs on every host without an ISO, an IPSW or
// a hypervisor: each case fails inside Build before any image work starts,
// and each asserts the exact diagnostic so that a skipped check cannot pass
// on the error that the unsupported-host stubs return.
func TestBuildChecksTheGuestBinary(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	script := filepath.Join(dir, "ownsand-guest")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	pePath := filepath.Join(dir, "ownsand-guest.exe")
	if err := os.WriteFile(pePath, minimalWindowsAMD64PE(), 0o755); err != nil {
		t.Fatal(err)
	}
	// The missing-ISO case is only meaningful when the helper itself is valid.
	if err := checkWindowsAMD64(pePath); err != nil {
		t.Fatalf("the PE fixture is not accepted as a Windows amd64 executable: %v", err)
	}
	if err := checkWindowsAMD64(script); err == nil {
		t.Fatal("a script was accepted as a Windows executable")
	}
	if err := checkDarwinARM64(script); err == nil {
		t.Fatal("a script was accepted as a macOS executable")
	}

	tests := []struct {
		name       string
		opts       Options
		wantPrefix string
		wantExact  string
	}{
		{
			name:       "macOS rejects a script as the guest helper",
			opts:       Options{GuestOS: ownsandv1.GuestOs_GUEST_OS_MACOS, IPSW: filepath.Join(dir, "missing.ipsw"), GuestBinary: script},
			wantPrefix: "imagebuild: the guest helper " + script + " is not a macOS executable: ",
		},
		{
			name:       "Windows rejects a script as the guest helper",
			opts:       Options{GuestOS: ownsandv1.GuestOs_GUEST_OS_WINDOWS, ISO: filepath.Join(dir, "missing.iso"), GuestBinary: script},
			wantPrefix: "imagebuild: the guest helper " + script + " is not a Windows executable: ",
		},
		{
			name:      "Windows without an ISO is rejected with a valid helper",
			opts:      Options{GuestOS: ownsandv1.GuestOs_GUEST_OS_WINDOWS, GuestBinary: pePath},
			wantExact: "imagebuild: a Windows image build needs --iso <path to a Windows ISO>",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.opts.ImagesDir = t.TempDir()
			err := Build(context.Background(), tt.opts)
			if err == nil {
				t.Fatal("Build succeeded")
			}
			if tt.wantExact != "" && err.Error() != tt.wantExact {
				t.Fatalf("Build error = %q; want exactly %q", err.Error(), tt.wantExact)
			}
			if !strings.HasPrefix(err.Error(), tt.wantPrefix) {
				t.Fatalf("Build error = %q; want prefix %q", err.Error(), tt.wantPrefix)
			}
			entries, err := os.ReadDir(tt.opts.ImagesDir)
			if err != nil || len(entries) != 0 {
				t.Fatalf("invalid input touched the images directory: %v, %v", entries, err)
			}
		})
	}
}

func TestBuildUnsupportedDoesNotCreateImagesDir(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("requires a host that cannot build either guest image")
	}
	for _, guestOS := range []ownsandv1.GuestOs{
		ownsandv1.GuestOs_GUEST_OS_MACOS,
		ownsandv1.GuestOs_GUEST_OS_WINDOWS,
	} {
		t.Run(guestOS.String(), func(t *testing.T) {
			dir := t.TempDir()
			imagesDir := filepath.Join(dir, "images")
			err := Build(t.Context(), Options{
				ImagesDir:   imagesDir,
				GuestOS:     guestOS,
				GuestBinary: fakeGuestBinary(t, guestOS),
				ISO:         filepath.Join(dir, "missing.iso"),
			})
			if !errors.Is(err, ErrUnsupported) {
				t.Fatalf("Build error = %v, want ErrUnsupported", err)
			}
			if _, err := os.Lstat(imagesDir); !os.IsNotExist(err) {
				t.Fatalf("unsupported build changed the images path: %v", err)
			}
		})
	}
}

// An already canceled prepared build returns the context error before it takes
// the destination lock or starts the builder, so the staging directory of an
// earlier failed build keeps its diagnostics. A live context starts the build.
func TestPreparedBuildCanceledKeepsStagedDiagnostics(t *testing.T) {
	t.Parallel()
	imagesDir := t.TempDir()
	dir, err := images.Dir(imagesDir, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	if err != nil {
		t.Fatal(err)
	}
	build := images.BuildDir(dir)
	diagnostic := filepath.Join(build, "console.log")
	const stagedDiagnostics = "earlier failed build"
	stageDiagnostics := func(t *testing.T) {
		t.Helper()
		if err := os.MkdirAll(build, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(diagnostic, []byte(stagedDiagnostics), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The fake builder resets staging first, as the Windows builder does.
	preparedBuild := func(started *int) *PreparedBuild {
		return &PreparedBuild{
			imageDir: images.WindowsDir,
			build: func(_ context.Context, dir string, _ Options) error {
				(*started)++
				staging := images.BuildDir(dir)
				if err := os.RemoveAll(staging); err != nil {
					return err
				}
				return os.MkdirAll(staging, 0o700)
			},
		}
	}

	t.Run("canceled context keeps staged diagnostics", func(t *testing.T) {
		stageDiagnostics(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		started := 0
		err := preparedBuild(&started).Build(ctx, imagesDir, lockTestLogger())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Build = %v, want context.Canceled", err)
		}
		if started != 0 {
			t.Errorf("the prepared build started %d times after cancellation", started)
		}
		if got, err := os.ReadFile(diagnostic); err != nil || string(got) != stagedDiagnostics {
			t.Fatalf("staged diagnostics = %q, %v; want %q", got, err, stagedDiagnostics)
		}
	})

	t.Run("live context starts and resets staging", func(t *testing.T) {
		stageDiagnostics(t)
		started := 0
		if err := preparedBuild(&started).Build(context.Background(), imagesDir, lockTestLogger()); err != nil {
			t.Fatalf("Build = %v, want nil", err)
		}
		if started != 1 {
			t.Fatalf("the prepared build started %d times, want 1", started)
		}
		if _, err := os.Lstat(diagnostic); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("live build staging still holds the earlier diagnostics: %v", err)
		}
	})
}
