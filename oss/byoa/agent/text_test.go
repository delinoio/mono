// SPDX-License-Identifier: Apache-2.0

package agent

import "testing"

func TestDiffs(t *testing.T) {
	for name, test := range map[string]struct{ got, want string }{
		"added":           {AddedFileDiff("a\nb\n"), "@@ -0,0 +1,2 @@\n+a\n+b\n"},
		"added empty":     {AddedFileDiff(""), ""},
		"deleted":         {DeletedFileDiff("a"), "@@ -1,1 +0,0 @@\n-a\n\\ No newline at end of file\n"},
		"equal":           {ReplacedTextDiff("a", "a"), ""},
		"replaced":        {ReplacedTextDiff("a\nold\nz\n", "a\nnew\nmore\nz\n"), "@@ -1,3 +1,4 @@\n a\n-old\n+new\n+more\n z\n"},
		"line feed added": {ReplacedTextDiff("a", "a\n"), "@@ -1,1 +1,1 @@\n-a\n\\ No newline at end of file\n+a\n"},
		"limited context": {
			ReplacedTextDiff("1\n2\n3\n4\n5\nx\n6\n7\n8\n9\n10\n", "1\n2\n3\n4\n5\ny\n6\n7\n8\n9\n10\n"),
			"@@ -3,7 +3,7 @@\n 3\n 4\n 5\n-x\n+y\n 6\n 7\n 8\n",
		},
	} {
		if test.got != test.want {
			t.Errorf("%s:\n%s\nwant:\n%s", name, test.got, test.want)
		}
	}
}

func TestValidIdentifier(t *testing.T) {
	for _, value := range []string{"opencode/big-pickle", "sonnet[1m]", "01a2-b", "gpt-6.2"} {
		if !ValidIdentifier(value) {
			t.Errorf("%q must be valid", value)
		}
	}
	for _, value := range []string{"", "--model", "a b", "a\nb", "a&calc", "%PATH%"} {
		if ValidIdentifier(value) {
			t.Errorf("%q must not be valid", value)
		}
	}
}
