// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
)

const emptyDiskInventory = "<plist><dict><key>images</key><array/></dict></plist>"

func TestMacOSStaleBuildRemoval(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mountPath string
		mountErr  error
		inventory func(t *testing.T, build string) string
		infoErr   error
		wantErr   string
	}{
		{name: "active Data mount", mountPath: "mnt", wantErr: "is still active"},
		{name: "mount at staging root", mountPath: ".", wantErr: "is still active"},
		{name: "unavailable mount table", mountErr: errors.New("mount table unavailable"), wantErr: "mount table unavailable"},
		{name: "inconclusive mount point", mountPath: "vanished", wantErr: "verify host mount point"},
		{name: "attached without a mount", inventory: func(_ *testing.T, build string) string {
			return diskInfoPlist(filepath.Join(build, images.MacOSDisk), "/dev/disk4")
		}, wantErr: "is still attached"},
		{name: "distinct case-equivalent disk", inventory: func(t *testing.T, build string) string {
			sibling := filepath.Join(filepath.Dir(build), "MACOS.BUILD")
			if err := os.Mkdir(sibling, 0o700); errors.Is(err, os.ErrExist) {
				t.Skip("requires a case-sensitive filesystem")
			} else if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(sibling, images.MacOSDisk)
			if err := os.WriteFile(path, []byte("sibling"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if got, err := os.ReadFile(path); err != nil || string(got) != "sibling" {
					t.Errorf("sibling disk = %q, %v", got, err)
				}
			})
			return diskInfoPlist(path, "/dev/disk4")
		}},
		{name: "attached disk alias", inventory: func(t *testing.T, build string) string {
			alias := filepath.Join(build+"-other", "linked.img")
			if err := os.Link(filepath.Join(build, images.MacOSDisk), alias); err != nil {
				t.Fatal(err)
			}
			return diskInfoPlist(alias, "/dev/disk4")
		}, wantErr: "is still attached"},
		{name: "missing case-equivalent path", inventory: func(t *testing.T, build string) string {
			sibling := filepath.Join(filepath.Dir(build), "MACOS.BUILD")
			if _, err := os.Stat(sibling); err == nil {
				t.Skip("requires a case-sensitive filesystem")
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			return diskInfoPlist(filepath.Join(sibling, images.MacOSDisk), "/dev/disk4")
		}, wantErr: "is still attached"},
		{name: "unavailable attachments", infoErr: errors.New("hdiutil unavailable"), wantErr: "hdiutil unavailable"},
		{name: "truncated inventory", inventory: func(*testing.T, string) string {
			return strings.TrimSuffix(emptyDiskInventory, "</plist>")
		}, wantErr: "attached disk inventory"},
		{name: "inventory without images array", inventory: func(*testing.T, string) string {
			return "<plist><dict><key>images</key><dict/></dict></plist>"
		}, wantErr: "no images array"},
		{name: "inventory without image path", inventory: func(*testing.T, string) string {
			return diskInfoPlist("", "/dev/disk4")
		}, wantErr: "invalid image path"},
		{name: "detached with an unrelated mounted image", mountPath: "../macos.build-other/mnt", inventory: func(_ *testing.T, build string) string {
			return diskInfoPlist(filepath.Join(build+"-other", images.MacOSDisk), "/dev/disk4")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build := filepath.Join(t.TempDir(), "macos.build")
			sentinel := filepath.Join(build, "mnt", "sentinel")
			if err := os.MkdirAll(filepath.Dir(sentinel), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(build+"-other", "mnt"), 0o700); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{sentinel, filepath.Join(build, images.MacOSDisk), filepath.Join(build+"-other", images.MacOSDisk)} {
				if err := os.WriteFile(path, []byte("preserve"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			mounts := func() ([]string, error) {
				if tc.mountPath == "" {
					return nil, tc.mountErr
				}
				return []string{filepath.Join(build, tc.mountPath)}, nil
			}
			run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
				if name != hdiutilPath || strings.Join(args, " ") != "info -plist" {
					t.Fatalf("unexpected host tool: %s %v", name, args)
				}
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("attachment check has no deadline")
				}
				if tc.inventory != nil {
					return []byte(tc.inventory(t, build)), tc.infoErr
				}
				return []byte(emptyDiskInventory), tc.infoErr
			}
			err := removeMacOSBuild(t.Context(), run, mounts, build)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), strconv.Quote(build)) {
					t.Fatalf("cleanup error = %v, want quoted staging path %q and %q", err, build, tc.wantErr)
				}
				if got, err := os.ReadFile(sentinel); err != nil || string(got) != "preserve" {
					t.Fatalf("staged sentinel = %q, %v", got, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(build); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("staging stat error = %v, want os.ErrNotExist", err)
			}
		})
	}
}
