// SPDX-License-Identifier: Apache-2.0

package metering

import "math"

// maxBatchOutput bounds the output limit of one batch line. No model produces
// this many tokens, so a larger limit can only overflow the sums.
const maxBatchOutput = 1 << 32

// Batch summarizes the work that a batch input file asks a provider to run. It
// holds quantities only, never content. It keeps sizes in place of tokens,
// because each candidate route has its own estimation settings.
type Batch struct {
	Model    string
	Requests int64
	// TextBytes, ToolBytes and TokenIDs sum the input of all lines. TextLines
	// and ToolLines count the lines that have such bytes, which bounds the
	// rounding of each line.
	TextBytes, TextLines, ToolBytes, ToolLines, TokenIDs int64
	Images, AudioMS                                      int64
	// Incomplete is set when a line has input that cannot be measured.
	Incomplete bool
	// MaxOutput sums the output limits of all lines.
	MaxOutput int64
	// The context fields hold the largest value of any line: the bytes, and the
	// tokens that do not depend on a setting, which are token IDs and the
	// output limit.
	ContextText, ContextTools, ContextFixed int64
}

// Add counts one request body of the file, whose output limit is maxOutput.
func (b *Batch) Add(body []byte, maxOutput int64) error {
	if maxOutput < 0 || maxOutput > maxBatchOutput {
		return ErrInvalid
	}
	q, m := estimate(body, maxOutput, Price{})
	present := func(size int64) int64 { return min(size, 1) }
	for _, sum := range []struct {
		total *int64
		value int64
	}{
		{&b.Requests, 1},
		{&b.TextBytes, m.text}, {&b.TextLines, present(m.text)},
		{&b.ToolBytes, m.tools}, {&b.ToolLines, present(m.tools)},
		{&b.TokenIDs, m.ids}, {&b.MaxOutput, maxOutput},
		{&b.Images, q.Images}, {&b.AudioMS, q.AudioMS},
	} {
		if sum.value < 0 || sum.value > math.MaxInt64-*sum.total {
			return ErrInvalid
		}
		*sum.total += sum.value
	}
	// A token holds at least one byte, so this bounds every token total.
	room := int64(math.MaxInt64)
	for _, size := range []int64{b.TextBytes, b.ToolBytes, b.TokenIDs, b.MaxOutput} {
		if size > room {
			return ErrInvalid
		}
		room -= size
	}
	b.Incomplete = b.Incomplete || q.Incomplete
	b.ContextText = max(b.ContextText, m.contextText)
	b.ContextTools = max(b.ContextTools, m.tools)
	b.ContextFixed = max(b.ContextFixed, m.contextIDs+maxOutput)
	return nil
}

// Priced reports whether p has the token rates that a charge for the reported
// usage of this batch needs.
func (b Batch) Priced(p Price) bool {
	_, known := Cost(Usage{Input: 1, Output: min(1, b.MaxOutput)}, p)
	return known
}

// Quote prices the whole file with the rates and estimation settings of one
// route. Its token counts are upper bounds of the sum of an Estimate of each
// line. As Estimate does, it reserves for a cache write of the input when that
// costs more.
func (b Batch) Quote(p Price) Quote {
	width := p.BytesPerToken
	if width <= 0 {
		width = 4
	}
	expected := p.ExpectedOutput
	if expected <= 0 {
		expected = 256
	}
	// The rounded-up tokens of several parts, from their total size.
	tokens := func(size, parts int64) int64 { return (size + parts*(width-1)) / width }
	q := Quote{Usage: Usage{
		Input: tokens(b.TextBytes, b.TextLines) + tokens(b.ToolBytes, b.ToolLines) + b.TokenIDs,
		// No line produces more than its limit or than the expected output.
		Output: b.MaxOutput,
		Images: b.Images, AudioMS: b.AudioMS, Incomplete: b.Incomplete,
	}}
	if b.Requests == 0 || expected <= b.MaxOutput/b.Requests {
		q.Output = b.Requests * expected
	}
	// The largest text, tools and fixed parts can belong to different lines,
	// which only raises the bound.
	q.ContextInput = tokens(b.ContextText, 1) + tokens(b.ContextTools, 1) + b.ContextFixed
	var known, capKnown bool
	q.Expected, known = Cost(q.Usage, p)
	write := q.Usage
	write.CacheWrite = write.Input
	if cost, ok := Cost(write, p); ok && known && cost > q.Expected {
		q.Usage, q.Expected = write, cost
	}
	atCap := q.Usage
	atCap.Output = b.MaxOutput
	q.Maximum, capKnown = Cost(atCap, p)
	q.Known = known && capKnown
	return q
}
