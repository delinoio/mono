// SPDX-License-Identifier: Apache-2.0

package metering

import "math"

// maxBatchOutput bounds the output limit of one batch line. No model produces
// this many tokens, so a larger limit can only overflow the sums.
const maxBatchOutput = 1 << 32

// Batch summarizes the work that a batch input file asks a provider to run. It
// holds quantities only, never content.
type Batch struct {
	Model    string
	Requests int64
	// Usage holds the expected quantities of all lines.
	Usage Usage
	// MaxOutput sums the output limits of all lines.
	MaxOutput int64
	// Context is the largest context that one line needs, input and output.
	Context int64
}

// Add counts one request body of the file, whose output limit is maxOutput.
func (b *Batch) Add(body []byte, maxOutput int64) error {
	if maxOutput < 0 || maxOutput > maxBatchOutput {
		return ErrInvalid
	}
	q := Estimate(body, maxOutput, Price{})
	for _, sum := range []struct {
		total *int64
		value int64
	}{
		{&b.Requests, 1},
		{&b.Usage.Input, q.Input}, {&b.Usage.Output, q.Output}, {&b.MaxOutput, maxOutput},
		{&b.Usage.Images, q.Images}, {&b.Usage.AudioMS, q.AudioMS},
	} {
		if sum.value < 0 || sum.value > math.MaxInt64-*sum.total {
			return ErrInvalid
		}
		*sum.total += sum.value
	}
	if b.Usage.Input > math.MaxInt64-b.Usage.Output || q.ContextInput > math.MaxInt64-maxOutput {
		return ErrInvalid
	}
	b.Usage.Incomplete = b.Usage.Incomplete || q.Incomplete
	b.Context = max(b.Context, q.ContextInput+maxOutput)
	return nil
}

// Priced reports whether p has the token rates that a charge for the reported
// usage of this batch needs.
func (b Batch) Priced(p Price) bool {
	_, known := Cost(Usage{Input: 1, Output: min(1, b.Usage.Output)}, p)
	return known
}

// Quote prices the whole file at one model's rates. As Estimate does, it
// reserves for a cache write of the input when that costs more.
func (b Batch) Quote(p Price) Quote {
	q := Quote{Usage: b.Usage, ContextInput: b.Context}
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
