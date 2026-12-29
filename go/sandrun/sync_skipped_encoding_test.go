// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"maps"
	"slices"
	"strings"
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestLocalSkippedMatcherPreservesInvalidPathComponents(t *testing.T) {
	t.Parallel()
	isSkipped := skippedMatcher([]string{"Sub", "parent/dir-\xff"}, localSkippedPathKey(sandrunv1.GuestOs_GUEST_OS_MACOS))
	for _, tc := range []struct {
		path string
		want bool
	}{
		{path: "sub/child-\xff", want: true},
		{path: "Parent/dir-\xff/child", want: true},
		{path: "Parent/dir-\xfe/child", want: false},
		{path: "Parent/dir-\uFFFD/child", want: false},
	} {
		if got := isSkipped(tc.path); got != tc.want {
			t.Errorf("isSkipped(%q) = %t, want %t", tc.path, got, tc.want)
		}
	}
}

func TestSyncKeepsValidPathBesideInvalidUTF8SkippedRoot(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	const skipped = "dir-\xff"
	const valid = "dir-\uFFFD/a.txt"
	dir := newRepo(t, map[string]string{valid: "valid file", "keep.txt": "keep"}, nil, "")
	// Insert the raw path into the index without creating it on disk.
	indexEntry := "160000 0123456789012345678901234567890123456789\t" + skipped + "\x00"
	gitWithInput(t, dir, strings.NewReader(indexEntry), "update-index", "-z", "--index-info")
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_MACOS)
	res, err := c.Sync(t.Context(), SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	if err != nil || res.Uploaded != 2 || !slices.Equal(res.Submodules, []string{skipped}) {
		t.Fatalf("sync = %+v, %v, want both files and the invalid skipped root", res, err)
	}
	if got := readGuest(t, ds, valid); got != "valid file" {
		t.Fatalf("guest contents = %q, want valid file", got)
	}
	if got := slices.Sorted(maps.Keys(guestManifest(t, ds).Files)); !slices.Equal(got, []string{valid, "keep.txt"}) {
		t.Fatalf("manifest paths = %q", got)
	}
}
