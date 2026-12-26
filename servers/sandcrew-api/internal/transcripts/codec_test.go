// SPDX-License-Identifier: FSL-1.1-ALv2

package transcripts

import (
	"strings"
	"testing"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"google.golang.org/protobuf/proto"
)

func TestRestartDiff(t *testing.T) {
	for _, tc := range []struct {
		name       string
		old        *string
		next, want string
	}{
		{"context", proto.String("1\n2\n3\n4\nold\n"), "1\n2\n3\n4\nnew\n", "--- a/file\n+++ b/file\n@@ -2,4 +2,4 @@\n 2\n 3\n 4\n-old\n+new\n"},
		{"new", nil, "new", "--- /dev/null\n+++ b/file\n@@ -0,0 +1,1 @@\n+new\n\\ No newline at end of file\n"},
		{"empty", nil, "", "--- /dev/null\n+++ b/file\n@@ -0,0 +0,0 @@\n"},
		{"unchanged", proto.String("same"), "same", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			unified(&out, &pb.Diff{Path: "file", OldText: tc.old, NewText: tc.next})
			want := tc.want
			if want != "" {
				want = "\n~~~diff\n" + want + "~~~\n"
			}
			if out.String() != want {
				t.Fatalf("got %q, want %q", out.String(), want)
			}
		})
	}
}
