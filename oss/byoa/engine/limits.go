// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"iter"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// The limits keep each message below the line limit of the protocol (4 MiB).
// JSON writes one byte of a text as at most 6 bytes, so the parts of one event
// have less than 600 KiB together.
const (
	maxTextChunk = 256 << 10
	maxOutput    = 200 << 10
	maxDiffs     = 200 << 10
	maxCommand   = 32 << 10
	maxPaths     = 64 << 10
	maxShortText = 4 << 10
	// itemCost is the length of the JSON syntax around one list item. It also
	// limits the number of empty items.
	itemCost = 32
)

// splitText yields valid UTF-8 parts of text.
func splitText(text string) iter.Seq[string] {
	return func(yield func(string) bool) {
		text = strings.ToValidUTF8(text, "\uFFFD")
		for text != "" {
			part := head(text, maxTextChunk)
			if !yield(part) {
				return
			}
			text = text[len(part):]
		}
	}
}

// head returns the longest prefix of at most limit bytes that ends at a
// character boundary.
func head(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

func tail(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	start := len(text) - limit
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[start:]
}

func clip(text string, limit int) string {
	return head(strings.ToValidUTF8(text, "\uFFFD"), limit)
}

// fitToolCall returns a copy within the limits. It keeps the end of the output,
// where a command usually prints its result.
func fitToolCall(call *byoav1.ToolCall) *byoav1.ToolCall {
	fitted := &byoav1.ToolCall{}
	if call != nil {
		fitted = proto.CloneOf(call)
	}
	limited := func(text, short string) string {
		if len(short) < len(text) {
			fitted.Truncated = true
		}
		return short
	}
	valid := func(text string) string { return strings.ToValidUTF8(text, "\uFFFD") }

	title := valid(fitted.GetTitle())
	fitted.Title = limited(title, head(title, maxShortText))
	command := valid(fitted.GetCommand())
	fitted.Command = limited(command, head(command, maxCommand))
	output := valid(fitted.GetOutput())
	fitted.Output = limited(output, tail(output, maxOutput))

	rest := maxPaths
	var paths []string
	for _, path := range fitted.GetPaths() {
		path = valid(path)
		// A shortened path would name another file.
		if len(path)+itemCost > rest {
			fitted.Truncated = true
			continue
		}
		rest -= len(path) + itemCost
		paths = append(paths, path)
	}
	fitted.Paths = paths

	rest = maxDiffs
	var diffs []*byoav1.FileDiff
	for _, diff := range fitted.GetDiffs() {
		path, text := valid(diff.GetPath()), valid(diff.GetUnifiedDiff())
		if len(path)+itemCost > rest {
			fitted.Truncated = true
			continue
		}
		rest -= len(path) + itemCost
		short := limited(text, head(text, rest))
		rest -= len(short)
		diffs = append(diffs, &byoav1.FileDiff{Path: path, UnifiedDiff: short})
	}
	fitted.Diffs = diffs
	return fitted
}
