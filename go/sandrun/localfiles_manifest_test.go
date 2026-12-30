// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// TestGuestMetadataPathRules checks the containment rules of the paths that
// sync reads from guest metadata, on every host. A backslash is a separator
// only on a Windows guest.
func TestGuestMetadataPathRules(t *testing.T) {
	t.Parallel()
	const digest = "0000000000000000000000000000000000000000000000000000000000000000"
	const windows, linux = sandrunv1.GuestOs_GUEST_OS_WINDOWS, sandrunv1.GuestOs_GUEST_OS_LINUX
	for _, p := range []string{`..\x`, `a\..\..\x`, `\x`, `\\host\share\x`, `C:\x`, "C:x", "a/.. /x", "a/.../x", "x:stream", "NUL"} {
		for _, osys := range []sandrunv1.GuestOs{windows, linux, sandrunv1.GuestOs_GUEST_OS_MACOS} {
			body, err := json.Marshal(manifest{Version: manifestVersion, PathsValidated: true, Files: map[string]manifestEntry{p: {}, "dir/kept.txt": {}}})
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"dir/kept.txt"}
			if osys != windows {
				want = append(want, p)
				slices.Sort(want)
			}
			m, dropped := parseManifest(body, osys)
			if got := slices.Sorted(maps.Keys(m.Files)); !slices.Equal(got, want) || dropped != 2-len(want) {
				t.Errorf("parseManifest(%q, %v) = %q, %d dropped, want %q", p, osys, got, dropped, want)
			}
			plan, err := planSync(&localList{}, m, nil, osys)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(plan.deleted, want) {
				t.Errorf("planSync(%q, %v) deletions = %q, want %q", p, osys, plan.deleted, want)
			}
			_, err = parseCreatedRecord([]byte(p+"\x00"+digest+"\x00"), osys)
			if valid := osys != windows; (err == nil) != valid {
				t.Errorf("parseCreatedRecord(%q, %v) = %v, want valid = %t", p, osys, err, valid)
			}
		}
	}
}

func TestParseManifestRejectsInvalidUTF8(t *testing.T) {
	t.Parallel()
	const entry = `{"size":1,"sha256":"00","mode":420}`
	for _, tc := range []struct {
		name      string
		raw       string
		wantPaths []string
	}{
		{name: "missing path validation", raw: `{"version":1,"files":{"a.txt":` + entry + `}}`},
		{name: "path validation false", raw: `{"version":1,"paths_validated":false,"files":{"a.txt":` + entry + `}}`},
		{name: "invalid byte in a path", raw: `{"version":1,"paths_validated":true,"files":{"a-` + "\xff" + `.txt":` + entry + `}}`},
		{name: "truncated multibyte sequence in a path", raw: `{"version":1,"paths_validated":true,"files":{"a-` + "\xe2\x82" + `.txt":` + entry + `}}`},
		{name: "invalid byte outside a path", raw: `{"version":1,"paths_validated":true,"files":{"a.txt":` + entry + "},\"x\":\"\xc3\x28\"}"},
		{name: "escaped replacement character", raw: `{"version":1,"paths_validated":true,"files":{"a-�.txt":` + entry + `}}`, wantPaths: []string{"a-�.txt"}},
		{name: "raw replacement character", raw: `{"version":1,"paths_validated":true,"files":{"a-` + "�" + `.txt":` + entry + `}}`, wantPaths: []string{"a-�.txt"}},
		{name: "valid manifest", raw: `{"version":1,"paths_validated":true,"files":{"a.txt":` + entry + `}}`, wantPaths: []string{"a.txt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, _ := parseManifest([]byte(tc.raw), sandrunv1.GuestOs_GUEST_OS_LINUX)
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
