// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestCaptureSize(t *testing.T) {
	t.Parallel()
	const linux, macOS = ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.GuestOs_GUEST_OS_MACOS
	for _, tc := range []struct {
		name    string
		guestOS ownsandv1.GuestOs
		memory  bool
		files   []string
	}{
		{"linux disk only", linux, false, []string{snapDisk}},
		{"linux with memory state", linux, true, []string{snapDisk, snapState, snapMachineID}},
		{"macOS disk only", macOS, false, []string{images.MacOSDisk, images.MacOSAuxStorage, images.MacOSHardwareModel, images.MacOSMachineID}},
		{"macOS with memory state", macOS, true, []string{images.MacOSDisk, images.MacOSAuxStorage, images.MacOSHardwareModel, images.MacOSMachineID, snapState}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			var want int64
			for i, name := range tc.files {
				if err := os.WriteFile(filepath.Join(dir, name), make([]byte, i+1), 0o600); err != nil {
					t.Fatal(err)
				}
				want += int64(i + 1)
			}
			if got, err := captureSize(dir, tc.guestOS, tc.memory, nil); err != nil || got != want {
				t.Fatalf("captureSize = %d, %v, want %d", got, err, want)
			}
			// Every required file must be readable, whether the read fails or
			// the file is missing.
			for _, failing := range tc.files {
				injected := errors.New("injected stat failure")
				stat := func(path string) (os.FileInfo, error) {
					if filepath.Base(path) == failing {
						return nil, injected
					}
					return os.Stat(path)
				}
				if _, err := captureSize(dir, tc.guestOS, tc.memory, stat); !errors.Is(err, injected) {
					t.Fatalf("captureSize with a failed read of %s = %v", failing, err)
				}
				path := filepath.Join(dir, failing)
				content, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if _, err := captureSize(dir, tc.guestOS, tc.memory, nil); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("captureSize without %s = %v", failing, err)
				}
				if err := os.WriteFile(path, content, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
