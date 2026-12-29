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
	// InputSizes sums the input of all lines.
	InputSizes
	Images, AudioMS int64
	AudioUnmeasured bool `json:",omitempty"`
	// WAVChecked records that the file was measured with the empty-chunk check.
	WAVChecked bool `json:",omitempty"`
	// Incomplete is set when a line has input that cannot be measured.
	Incomplete bool
	// MaxOutput sums the output limits of all lines.
	MaxOutput int64
	// The context fields hold the largest value of any line: the bytes, and the
	// tokens that do not depend on a setting, which are token IDs and the
	// output limit.
	ContextText, ContextTools, ContextFixed int64
	// Uncached and FiveMinutes are the parts of InputSizes of the lines that
	// ask for no cache write and for a 5-minute write. All other input asks for
	// a 1-hour write. Facts that were stored before the gateway kept lifetimes
	// have no parts, so all their input counts as 1-hour writes. No lifetime
	// costs more, so such a file is never reserved below its lines.
	Uncached, FiveMinutes InputSizes `json:",omitzero"`
}

// InputSizes sums the input sizes of lines of a batch.
type InputSizes struct {
	// TextBytes, ToolBytes and TokenIDs sum the input. TextLines and ToolLines
	// count the lines that have such bytes, which bounds the rounding of each
	// line.
	TextBytes, TextLines, ToolBytes, ToolLines, TokenIDs int64
}

func (s InputSizes) plus(o InputSizes) InputSizes {
	return InputSizes{
		TextBytes: s.TextBytes + o.TextBytes, TextLines: s.TextLines + o.TextLines,
		ToolBytes: s.ToolBytes + o.ToolBytes, ToolLines: s.ToolLines + o.ToolLines,
		TokenIDs: s.TokenIDs + o.TokenIDs,
	}
}

func (s InputSizes) minus(o InputSizes) InputSizes {
	return InputSizes{
		TextBytes: s.TextBytes - o.TextBytes, TextLines: s.TextLines - o.TextLines,
		ToolBytes: s.ToolBytes - o.ToolBytes, ToolLines: s.ToolLines - o.ToolLines,
		TokenIDs: s.TokenIDs - o.TokenIDs,
	}
}

// Add counts one request body of the file, whose output limit is maxOutput.
func (b *Batch) Add(body []byte, maxOutput int64) error {
	if maxOutput < 0 || maxOutput > maxBatchOutput {
		return ErrInvalid
	}
	wavChecked := b.WAVChecked || b.AudioMS == 0 && !b.Incomplete
	m := Measure(body)
	present := func(size int64) int64 { return min(size, 1) }
	line := InputSizes{
		TextBytes: m.text, TextLines: present(m.text),
		ToolBytes: m.tools, ToolLines: present(m.tools),
		TokenIDs: m.ids,
	}
	for _, sum := range []struct {
		total *int64
		value int64
	}{
		{&b.Requests, 1},
		{&b.TextBytes, line.TextBytes}, {&b.TextLines, line.TextLines},
		{&b.ToolBytes, line.ToolBytes}, {&b.ToolLines, line.ToolLines},
		{&b.TokenIDs, line.TokenIDs}, {&b.MaxOutput, maxOutput},
		{&b.Images, m.images}, {&b.AudioMS, m.audioMS},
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
	// A part never exceeds its total, so these sums cannot overflow.
	switch m.lifetime {
	case noCacheLifetime:
		b.Uncached = b.Uncached.plus(line)
	case fiveMinutes:
		b.FiveMinutes = b.FiveMinutes.plus(line)
	}
	b.Incomplete = b.Incomplete || !m.complete
	b.AudioUnmeasured = b.AudioUnmeasured || m.audioUnmeasured
	b.WAVChecked = wavChecked
	// Keep the context dimensions that an estimate with default width uses.
	context := m.contextSize(defaultBytesPerToken)
	b.ContextText = max(b.ContextText, context.text)
	b.ContextTools = max(b.ContextTools, m.tools)
	b.ContextFixed = max(b.ContextFixed, context.ids+maxOutput)
	return nil
}

// Priced reports whether p has the token rates that a charge for the reported
// usage of this batch needs.
func (b Batch) Priced(p Price) bool {
	_, known := Cost(Usage{Input: 1, Output: min(1, b.MaxOutput)}, p)
	return known
}

// Quote prices the whole file with the rates and estimation settings of one
// route. Its token counts and costs are upper bounds of the sum of an Estimate
// of each line. As Estimate does, it reserves for a cache write of the input of
// a line, at the rate of the lifetime that the line asks for, when that costs
// more.
func (b Batch) Quote(p Price) Quote {
	width := p.BytesPerToken
	if width <= 0 {
		width = defaultBytesPerToken
	}
	expected := p.ExpectedOutput
	if expected <= 0 {
		expected = 256
	}
	// The rounded-up tokens of several parts, from their total size.
	tokens := func(size, parts int64) int64 { return (size + parts*(width-1)) / width }
	input := func(s InputSizes) int64 {
		return tokens(s.TextBytes, s.TextLines) + tokens(s.ToolBytes, s.ToolLines) + s.TokenIDs
	}
	lifetimes := [...]int64{
		noCacheLifetime: input(b.Uncached),
		fiveMinutes:     input(b.FiveMinutes),
		oneHour:         input(b.InputSizes.minus(b.Uncached).minus(b.FiveMinutes)),
	}
	estimate := Usage{
		// No line produces more than its limit or than the expected output.
		Output: b.MaxOutput,
		Images: b.Images, AudioMS: b.AudioMS, Incomplete: b.Incomplete, AudioUnmeasured: b.AudioUnmeasured,
	}.withWAVCheck(b.WAVChecked)
	estimate.Incomplete = estimate.Incomplete || estimate.AudioUnmeasured && p.MayChargeAudio()
	q := Quote{Usage: estimate}
	for _, count := range lifetimes {
		q.Input += count
	}
	if b.Requests == 0 || expected <= b.MaxOutput/b.Requests {
		q.Output = b.Requests * expected
	}
	// The largest text, tools and fixed parts can belong to different lines,
	// which only raises the bound.
	q.ContextInput = tokens(b.ContextText, 1) + tokens(b.ContextTools, 1) + b.ContextFixed
	for i, count := range lifetimes {
		lifetime := cacheLifetime(i)
		if count == 0 || !p.writesCostMore(q.Input, lifetime) {
			continue
		}
		q.CacheWrite += count
		switch lifetime {
		case fiveMinutes:
			q.CacheWrite5m = count
		case oneHour:
			q.CacheWrite1h = count
		}
	}
	var known, capKnown bool
	q.Expected, known = b.reserve(q.Usage, p)
	atCap := q.Usage
	atCap.Output = b.MaxOutput
	q.Maximum, capKnown = b.reserve(atCap, p)
	q.Known = known && capKnown
	return q
}

// reserve returns the micro-USD to hold for the total usage of the file. An
// estimate of one line rounds to whole micro-USD on its own, half up, so the
// sum of the lines can exceed the rounded total by half a micro-USD for each
// line. A total of 0 means that every line also rounds to 0.
func (b Batch) reserve(total Usage, p Price) (int64, bool) {
	cost, known := Cost(total, p)
	if !known || cost == 0 {
		return cost, known
	}
	rounding := b.Requests / 2
	if cost > math.MaxInt64-rounding {
		return 0, false
	}
	return cost + rounding, true
}
