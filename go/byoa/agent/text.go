// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

var escapePattern = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")

// identifierPattern accepts the characters of the session IDs and model names
// of the supported agents, for example "opencode/big-pickle" and "sonnet[1m]".
// It rejects a leading "-", because some values become command arguments. The
// callers check the length, because a regular expression of Go cannot repeat
// more than 1000 times.
var identifierPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+\[\]-]*$`)

const maximumModelName = 256

// ValidIdentifier reports whether a model name is safe to pass to an agent.
func ValidIdentifier(value string) bool {
	return len(value) <= maximumModelName && identifierPattern.MatchString(value)
}

// ValidSessionID reports whether a session ID is safe to pass to an agent. It
// permits each length that a run reports, so that a later run can continue the
// session.
func ValidSessionID(value string) bool {
	return len(value) <= maximumID && identifierPattern.MatchString(value)
}

// cut returns the longest prefix of at most limit bytes that ends between two
// characters.
func cut(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

// AddedFileDiff returns the unified diff of a new file.
func AddedFileDiff(content string) string { return wholeFileDiff(content, "+", "@@ -0,0 +1,%d @@\n") }

// DeletedFileDiff returns the unified diff of a deleted file.
func DeletedFileDiff(content string) string { return wholeFileDiff(content, "-", "@@ -1,%d +0,0 @@\n") }

func wholeFileDiff(content, sign, header string) string {
	if content == "" {
		return ""
	}
	lines, terminated := splitLines(content)
	var diff strings.Builder
	fmt.Fprintf(&diff, header, len(lines))
	writeLines(&diff, sign, lines, terminated)
	return diff.String()
}

// ReplacedTextDiff returns a unified diff that replaces one text with another.
// The line numbers are relative to the texts, because the caller does not
// know their position in the file.
func ReplacedTextDiff(before, after string) string {
	if before == after {
		return ""
	}
	if before == "" {
		return AddedFileDiff(after)
	}
	if after == "" {
		return DeletedFileDiff(before)
	}
	oldLines, oldTerminated := splitLines(before)
	newLines, newTerminated := splitLines(after)
	// Show the common lines at both ends as context, at most three. A line is
	// common only if both texts also end it in the same way, because a context
	// line at the start of a hunk always ends with a line feed.
	head := 0
	for head < len(oldLines) && head < len(newLines) && oldLines[head] == newLines[head] &&
		(head < len(oldLines)-1 || oldTerminated) == (head < len(newLines)-1 || newTerminated) {
		head++
	}
	tail := 0
	for oldTerminated == newTerminated && tail < len(oldLines)-head && tail < len(newLines)-head &&
		oldLines[len(oldLines)-1-tail] == newLines[len(newLines)-1-tail] {
		tail++
	}
	first, last := max(0, head-3), max(0, tail-3)
	var diff strings.Builder
	fmt.Fprintf(&diff, "@@ -%d,%d +%d,%d @@\n", first+1, len(oldLines)-first-last, first+1, len(newLines)-first-last)
	writeLines(&diff, " ", oldLines[first:head], true)
	writeLines(&diff, "-", oldLines[head:len(oldLines)-tail], tail > 0 || oldTerminated)
	writeLines(&diff, "+", newLines[head:len(newLines)-tail], tail > 0 || newTerminated)
	writeLines(&diff, " ", oldLines[len(oldLines)-tail:len(oldLines)-last], last > 0 || oldTerminated)
	return diff.String()
}

func splitLines(text string) (lines []string, terminated bool) {
	text, terminated = strings.CutSuffix(text, "\n")
	return strings.Split(text, "\n"), terminated
}

func writeLines(diff *strings.Builder, sign string, lines []string, terminated bool) {
	for _, line := range lines {
		diff.WriteString(sign + line + "\n")
	}
	if len(lines) > 0 && !terminated {
		diff.WriteString("\\ No newline at end of file\n")
	}
}
