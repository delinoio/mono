// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"fmt"
	"strings"
	"testing"
)

func TestDiffs(t *testing.T) {
	t.Parallel()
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

func TestReplacedTextDiffKeepsUnchangedLines(t *testing.T) {
	t.Parallel()
	const noNewline = "\\ No newline at end of file\n"
	for name, test := range map[string]struct{ before, after, want string }{
		"deletion between lines": {"a\nb\nc\nd\n", "a\nc\nd\n", "@@ -1,4 +1,3 @@\n a\n-b\n c\n d\n"},
		"first line deleted":     {"a\nb\nc\n", "b\nc\n", "@@ -1,3 +1,2 @@\n-a\n b\n c\n"},
		"last line deleted":      {"a\nb\n", "a\n", "@@ -1,2 +1,1 @@\n a\n-b\n"},
		"appended to two lines":  {"a\nb\n", "a\nb\nc\n", "@@ -1,2 +1,3 @@\n a\n b\n+c\n"},
		"appended to three":      {"a\nb\nc\n", "a\nb\nc\nd\n", "@@ -1,3 +1,4 @@\n a\n b\n c\n+d\n"},
		"replaced between lines": {"a\nb\nc\n", "a\nX\nc\n", "@@ -1,3 +1,3 @@\n a\n-b\n+X\n c\n"},
		"appended without a final line feed": {
			"a\nb\n", "a\nb\nc", "@@ -1,2 +1,3 @@\n a\n b\n+c\n" + noNewline,
		},
		"appended after a line without a line feed": {
			"x", "x\ny", "@@ -1,1 +1,2 @@\n-x\n" + noNewline + "+x\n+y\n" + noNewline,
		},
		"limited context before": {
			"1\n2\n3\n4\n5\n", "1\n2\n3\n4\n5\n6\n", "@@ -3,3 +3,4 @@\n 3\n 4\n 5\n+6\n",
		},
		"limited context after": {
			"0\n1\n2\n3\n4\n", "1\n2\n3\n4\n", "@@ -1,4 +1,3 @@\n-0\n 1\n 2\n 3\n",
		},
		"nothing before": {"", "a\n", AddedFileDiff("a\n")},
		"nothing after":  {"a\n", "", DeletedFileDiff("a\n")},
	} {
		got := ReplacedTextDiff(test.before, test.after)
		if got != test.want {
			t.Errorf("%s:\n%s\nwant:\n%s", name, got, test.want)
		}
		if test.before != "" && test.after != "" {
			checkHunk(t, got, test.before, test.after)
		}
	}
}

// Every pair of short texts must give a hunk that matches both of them.
func TestReplacedTextDiffMatchesBothTexts(t *testing.T) {
	t.Parallel()
	texts, bodies := []string{}, []string{""}
	for range 4 {
		next := []string{}
		for _, body := range bodies {
			next = append(next, body+"a\n", body+"b\n")
		}
		bodies = next
		for _, body := range bodies {
			texts = append(texts, body, strings.TrimSuffix(body, "\n"))
		}
	}
	for _, before := range texts {
		for _, after := range texts {
			if before != after {
				checkHunk(t, ReplacedTextDiff(before, after), before, after)
			}
		}
	}
}

// checkHunk verifies that each side of a hunk has the number of lines of its
// header and is the same part of its text, including the final line feed.
func checkHunk(t *testing.T, diff, before, after string) {
	t.Helper()
	header, body, _ := strings.Cut(diff, "\n")
	var starts, counts [2]int
	if _, err := fmt.Sscanf(header, "@@ -%d,%d +%d,%d @@", &starts[0], &counts[0], &starts[1], &counts[1]); err != nil {
		t.Fatalf("%q to %q: header %q: %v", before, after, header, err)
	}
	var sides [2][]string
	var sign byte
	for _, line := range strings.SplitAfter(body, "\n") {
		switch {
		case line == "":
		case line[0] == '\\':
			// The marker applies to the sides of the line before it.
			for side, other := range []byte{'+', '-'} {
				if sign != other {
					last := len(sides[side]) - 1
					sides[side][last] = strings.TrimSuffix(sides[side][last], "\n")
				}
			}
		default:
			sign = line[0]
			for side, other := range []byte{'+', '-'} {
				if sign != other {
					sides[side] = append(sides[side], line[1:])
				}
			}
		}
	}
	for side, text := range []string{before, after} {
		lines := strings.SplitAfter(text, "\n")
		if lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		first, end := starts[side]-1, starts[side]-1+counts[side]
		if len(sides[side]) != counts[side] || first < 0 || end > len(lines) ||
			strings.Join(sides[side], "") != strings.Join(lines[first:end], "") {
			t.Fatalf("%q to %q: side %d does not match its text:\n%s", before, after, side, diff)
		}
	}
}

func TestValidSessionID(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", maximumID-1)
	for _, value := range []string{"a", "opencode/big-pickle", "a" + long} {
		if !ValidSessionID(value) {
			t.Errorf("%q must be valid", value)
		}
	}
	for _, value := range []string{"", "-a", "a b", "a\n", "ab" + long} {
		if ValidSessionID(value) {
			t.Errorf("%q must not be valid", value)
		}
	}
	// A model name keeps the shorter limit.
	if !ValidIdentifier("a"+long[:255]) || ValidIdentifier("a"+long[:256]) {
		t.Error("a model name has at most 256 characters")
	}
}

func TestValidIdentifier(t *testing.T) {
	t.Parallel()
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
