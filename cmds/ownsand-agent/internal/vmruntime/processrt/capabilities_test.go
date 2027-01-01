// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"runtime"
	"slices"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestCapabilitiesReportHostGuestAndMacOSSupport(t *testing.T) {
	t.Parallel()
	caps := (&Runtime{}).Capabilities(context.Background())
	wantGuestOS, wantBaseImage := ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.BaseImage_BASE_IMAGE_LINUX
	wantMacOSGuests := false
	if runtime.GOOS == "darwin" {
		wantGuestOS, wantBaseImage = ownsandv1.GuestOs_GUEST_OS_MACOS, ownsandv1.BaseImage_BASE_IMAGE_MACOS
		wantMacOSGuests = runtime.GOARCH == "arm64"
	}
	if !slices.Equal(caps.GuestOSes, []ownsandv1.GuestOs{wantGuestOS}) {
		t.Errorf("GuestOSes = %v, want [%v]", caps.GuestOSes, wantGuestOS)
	}
	if !slices.Equal(caps.BaseImages, []ownsandv1.BaseImage{wantBaseImage}) {
		t.Errorf("BaseImages = %v, want [%v]", caps.BaseImages, wantBaseImage)
	}
	if caps.MacOSGuestsSupported != wantMacOSGuests {
		t.Errorf("MacOSGuestsSupported = %v, want %v", caps.MacOSGuestsSupported, wantMacOSGuests)
	}
}

func TestMacOSGuestsSupportedOn(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		goos, goarch string
		want         bool
	}{
		{goos: "darwin", goarch: "arm64", want: true},
		{goos: "darwin", goarch: "amd64", want: false},
		{goos: "linux", goarch: "arm64", want: false},
		{goos: "linux", goarch: "amd64", want: false},
		{goos: "windows", goarch: "amd64", want: false},
	} {
		if got := macOSGuestsSupportedOn(tt.goos, tt.goarch); got != tt.want {
			t.Errorf("macOSGuestsSupportedOn(%q, %q) = %v, want %v", tt.goos, tt.goarch, got, tt.want)
		}
	}
}
