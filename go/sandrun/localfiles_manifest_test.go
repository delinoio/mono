// SPDX-License-Identifier: Apache-2.0

package sandrun

import "testing"

func TestParseManifestRejectsInvalidUTF8(t *testing.T) {
	t.Parallel()
	const entry = `{"size":1,"sha256":"00","mode":420}`
	for _, tc := range []struct {
		name      string
		raw       string
		wantPaths []string
	}{
		{name: "invalid byte in a path", raw: `{"version":1,"files":{"a-` + "\xff" + `.txt":` + entry + `}}`},
		{name: "truncated multibyte sequence in a path", raw: `{"version":1,"files":{"a-` + "\xe2\x82" + `.txt":` + entry + `}}`},
		{name: "invalid byte outside a path", raw: `{"version":1,"files":{"a.txt":` + entry + "},\"x\":\"\xc3\x28\"}"},
		{name: "escaped replacement character", raw: `{"version":1,"files":{"a-�.txt":` + entry + `}}`, wantPaths: []string{"a-�.txt"}},
		{name: "raw replacement character", raw: `{"version":1,"files":{"a-` + "�" + `.txt":` + entry + `}}`, wantPaths: []string{"a-�.txt"}},
		{name: "valid manifest", raw: `{"version":1,"files":{"a.txt":` + entry + `}}`, wantPaths: []string{"a.txt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := parseManifest([]byte(tc.raw))
			if m.Version != manifestVersion || m.Files == nil {
				t.Fatalf("manifest is not well-formed: %+v", m)
			}
			if len(m.Files) != len(tc.wantPaths) {
				t.Fatalf("got %d files, want %v: %+v", len(m.Files), tc.wantPaths, m.Files)
			}
			for _, p := range tc.wantPaths {
				if _, ok := m.Files[p]; !ok {
					t.Fatalf("missing path %q in %+v", p, m.Files)
				}
			}
		})
	}
}
