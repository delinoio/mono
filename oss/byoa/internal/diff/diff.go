// SPDX-License-Identifier: Apache-2.0

// Package diff writes the change of one file in unified diff format. Some
// agents report the old and the new text instead of a diff.
package diff

import (
	"fmt"
	"strings"

	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// context is the number of unchanged lines around a change.
const context = 3

// maxCells limits the table of the comparison. A larger change becomes one
// block that removes the old lines and adds the new lines.
const maxCells = 4 << 20

// Added returns the diff of a new file.
func Added(path, text string) *byoav1.FileDiff { return build(path, nil, &text) }

// Deleted returns the diff of a removed file.
func Deleted(path, text string) *byoav1.FileDiff { return build(path, &text, nil) }

// Changed returns the diff between two texts of a file.
func Changed(path, before, after string) *byoav1.FileDiff { return build(path, &before, &after) }

type kind byte

const (
	same   kind = ' '
	remove kind = '-'
	add    kind = '+'
)

type edit struct {
	kind kind
	line string
}

func build(path string, before, after *string) *byoav1.FileDiff {
	oldName, newName := "a/"+strings.TrimPrefix(path, "/"), "b/"+strings.TrimPrefix(path, "/")
	var oldLines, newLines []string
	if before == nil {
		oldName = "/dev/null"
	} else {
		oldLines = split(*before)
	}
	if after == nil {
		newName = "/dev/null"
	} else {
		newLines = split(*after)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "--- %s\n+++ %s\n", oldName, newName)
	writeHunks(&out, compare(oldLines, newLines))
	return &byoav1.FileDiff{Path: path, UnifiedDiff: out.String()}
}

// split keeps the line feed of each line, so that a missing one at the end of
// the file is visible.
func split(text string) []string {
	if text == "" {
		return nil
	}
	return strings.SplitAfter(strings.TrimSuffix(text, "\n"), "\n")
}

func compare(before, after []string) []edit {
	start := 0
	for start < len(before) && start < len(after) && line(before[start]) == line(after[start]) {
		start++
	}
	end := 0
	for end < len(before)-start && end < len(after)-start && line(before[len(before)-1-end]) == line(after[len(after)-1-end]) {
		end++
	}
	var edits []edit
	for _, text := range before[:start] {
		edits = append(edits, edit{same, text})
	}
	edits = append(edits, middle(before[start:len(before)-end], after[start:len(after)-end])...)
	for _, text := range before[len(before)-end:] {
		edits = append(edits, edit{same, text})
	}
	return edits
}

func line(text string) string { return strings.TrimSuffix(text, "\n") }

// middle finds the longest common subsequence of the lines.
func middle(before, after []string) []edit {
	var edits []edit
	if len(before)*len(after) > maxCells {
		for _, text := range before {
			edits = append(edits, edit{remove, text})
		}
		for _, text := range after {
			edits = append(edits, edit{add, text})
		}
		return edits
	}
	width := len(after) + 1
	table := make([]int32, (len(before)+1)*width)
	for i := len(before) - 1; i >= 0; i-- {
		for j := len(after) - 1; j >= 0; j-- {
			if line(before[i]) == line(after[j]) {
				table[i*width+j] = table[(i+1)*width+j+1] + 1
			} else {
				table[i*width+j] = max(table[(i+1)*width+j], table[i*width+j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(before) || j < len(after) {
		switch {
		case i < len(before) && j < len(after) && line(before[i]) == line(after[j]):
			edits = append(edits, edit{same, before[i]})
			i++
			j++
		case j == len(after) || i < len(before) && table[(i+1)*width+j] >= table[i*width+j+1]:
			edits = append(edits, edit{remove, before[i]})
			i++
		default:
			edits = append(edits, edit{add, after[j]})
			j++
		}
	}
	return edits
}

func writeHunks(out *strings.Builder, edits []edit) {
	oldLine, newLine := 1, 1
	for at := 0; at < len(edits); {
		if edits[at].kind == same {
			oldLine++
			newLine++
			at++
			continue
		}
		from := max(0, at-context)
		to := at
		// Two changes with at most 2*context lines between them share a hunk.
		for next := at; next < len(edits) && next <= to+2*context; next++ {
			if edits[next].kind != same {
				to = next
			}
		}
		end := min(len(edits), to+context+1)
		oldStart, newStart := oldLine-(at-from), newLine-(at-from)
		var oldCount, newCount int
		var body strings.Builder
		for _, e := range edits[from:end] {
			if e.kind != add {
				oldCount++
			}
			if e.kind != remove {
				newCount++
			}
			fmt.Fprintf(&body, "%c%s\n", e.kind, line(e.line))
		}
		fmt.Fprintf(out, "@@ -%s +%s @@\n%s", position(oldStart, oldCount), position(newStart, newCount), body.String())
		oldLine, newLine = oldStart+oldCount, newStart+newCount
		at = end
	}
}

func position(start, count int) string {
	if count == 0 {
		start--
	}
	if count == 1 {
		return fmt.Sprint(start)
	}
	return fmt.Sprintf("%d,%d", start, count)
}
