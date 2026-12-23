// SPDX-License-Identifier: FSL-1.1-ALv2

package snapxfer

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestExportRejectsAnUnresolvableLinkBeforeUpload(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		// Windows cleans ".." lexically, so these links can resolve there.
		t.Skip("Unix symbolic link resolution")
	}
	tests := map[string]struct {
		links [][2]string
		entry string
	}{
		"link to itself":                   {links: [][2]string{{"self", "self"}}, entry: "self"},
		"dot-dot after a link to the root": {links: [][2]string{{"a", "."}, {"b", "a/.."}}, entry: "b"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := t.TempDir()
			for _, l := range tt.links {
				if err := os.Symlink(l[1], filepath.Join(src, l[0])); err != nil {
					t.Skipf("symbolic links are unavailable: %v", err)
				}
			}
			b := newBucket(t)
			tr := &Transfer{HTTP: b.srv.Client(), URLs: b, Logger: quietLogger(), TempDir: t.TempDir()}
			parts, size, err := tr.Export(context.Background(), "snap", src, 4096)
			if err == nil {
				t.Fatal("export packed a link that import rejects")
			}
			if !strings.Contains(err.Error(), `"`+tt.entry+`"`) || strings.Contains(err.Error(), "a/..") {
				t.Errorf("error %q must name the entry and not the target", err)
			}
			if parts != nil || size != 0 {
				t.Errorf("parts = %v, size = %d, want nil parts and zero size", parts, size)
			}
			b.mu.Lock()
			requests, objects := b.requests, len(b.objects)
			b.mu.Unlock()
			if requests != 0 || objects != 0 {
				t.Errorf("URL requests = %d, uploads = %d, want zero for both", requests, objects)
			}
			if names := listDir(t, tr.TempDir); len(names) != 0 {
				t.Errorf("export left %v", names)
			}
		})
	}
}
