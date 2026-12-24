// SPDX-License-Identifier: Apache-2.0

package diff

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiffFormat(t *testing.T) {
	for name, tc := range map[string]struct{ got, want string }{
		"added":   {Added("/w/a.txt", "one\ntwo\n").GetUnifiedDiff(), "--- /dev/null\n+++ b/w/a.txt\n@@ -0,0 +1,2 @@\n+one\n+two\n"},
		"deleted": {Deleted("a.txt", "one\n").GetUnifiedDiff(), "--- a/a.txt\n+++ /dev/null\n@@ -1 +0,0 @@\n-one\n"},
		"changed": {Changed("a.txt", "1\n2\n3\n4\n5\n", "1\n2\nx\n4\n5\n").GetUnifiedDiff(), "--- a/a.txt\n+++ b/a.txt\n@@ -1,5 +1,5 @@\n 1\n 2\n-3\n+x\n 4\n 5\n"},
		"same":    {Changed("a.txt", "1\n", "1\n").GetUnifiedDiff(), "--- a/a.txt\n+++ b/a.txt\n"},
		"empty":   {Added("a.txt", "").GetUnifiedDiff(), "--- /dev/null\n+++ b/a.txt\n"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s:\ngot  %q\nwant %q", name, tc.got, tc.want)
		}
	}
}

// Git applies the diff of changes at different positions, so the positions and
// the counts of the hunks are correct.
func TestGitAppliesTheDiff(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	lines := func(edit func(i int) string) string {
		var out strings.Builder
		for i := range 60 {
			out.WriteString(edit(i))
		}
		return out.String()
	}
	plain := func(i int) string { return fmt.Sprintf("line %d\n", i) }
	before := lines(plain)
	for name, after := range map[string]string{
		"first":  "new\n" + before,
		"last":   before + "new\n",
		"remove": lines(func(i int) string { return map[bool]string{true: "", false: plain(i)}[i == 30] }),
		"far apart": lines(func(i int) string {
			return map[bool]string{true: "changed\nadded\n", false: plain(i)}[i == 5 || i == 40]
		}),
		"near": lines(func(i int) string {
			return map[bool]string{true: "changed\n", false: plain(i)}[i == 20 || i == 26 || i == 33]
		}),
		"all": "other\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "a.txt")
			if err := os.WriteFile(file, []byte(before), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(git, "apply", "-")
			cmd.Dir = dir
			// Without this a repository around the temporary directory counts.
			cmd.Env = append(os.Environ(), "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
			patch := Changed("a.txt", before, after).GetUnifiedDiff()
			cmd.Stdin = strings.NewReader(patch)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git apply: %v\n%s\n%s", err, output, patch)
			}
			if got, _ := os.ReadFile(file); string(got) != after {
				t.Fatalf("patched file differs:\n%s", patch)
			}
		})
	}
}

func TestLargeChangeIsOneBlock(t *testing.T) {
	before, after := strings.Repeat("a\n", 3000), strings.Repeat("b\n", 3000)
	if got := strings.Count(Changed("a.txt", before, after).GetUnifiedDiff(), "@@ -"); got != 1 {
		t.Fatalf("%d hunks, want 1", got)
	}
}
