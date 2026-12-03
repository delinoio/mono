// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// guestLicenseSource is the license file of the guest helper in the checkout.
var guestLicenseSource = filepath.Join("..", "..", "..", "ownsand-guest", "LICENSE")

func TestGuestLicenseCopyMatchesTheSource(t *testing.T) {
	t.Parallel()
	source, err := os.ReadFile(guestLicenseSource)
	if err != nil {
		t.Fatal(err)
	}
	if len(guestLicense) == 0 {
		t.Fatal("the embedded guest license is empty")
	}
	if !bytes.Equal(guestLicense, source) {
		t.Fatalf("the embedded guest license (%d bytes) differs from %s (%d bytes); copy the source over imagebuild/ownsand-guest-license.txt",
			len(guestLicense), guestLicenseSource, len(source))
	}
}
