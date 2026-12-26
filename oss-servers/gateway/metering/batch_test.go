// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"strings"
	"testing"
)

// A batch quote applies the estimation settings of a route, as an estimate of
// each line would.
func TestBatchQuoteEstimationSettings(t *testing.T) {
	t.Parallel()
	line := func(text int) []byte {
		return []byte(`{"model":"m","messages":[{"content":"` + strings.Repeat("a", text) + `"}],"tools":[{"name":"f"}]}`)
	}
	for _, test := range []struct {
		name  string
		texts []int
		price Price
	}{
		{"default", []int{400, 400}, Price{}},
		{"byte tokens", []int{400, 400}, Price{BytesPerToken: 1}},
		{"expected output above the default", []int{400, 400}, Price{ExpectedOutput: 1024}},
		{"expected output below the default", []int{400, 400}, Price{ExpectedOutput: 16}},
		{"uneven lines", []int{1, 7, 402}, Price{BytesPerToken: 3, ExpectedOutput: 1024}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			price := test.price
			price.InputUSD, price.OutputUSD = "0.000001", "0.000002"
			var batch Batch
			var input, output, context int64
			for _, size := range test.texts {
				if err := batch.Add(line(size), 2048); err != nil {
					t.Fatal(err)
				}
				one := Estimate(line(size), 2048, price)
				input, output, context = input+one.Input, output+one.Output, max(context, one.ContextInput+2048)
			}
			q := batch.Quote(price)
			// The batch keeps total sizes, so it can round up at most once more
			// for the text and once for the tools of each line.
			slack := 2 * int64(len(test.texts))
			if !q.Known || q.Output != output || q.Input < input || q.Input > input+slack || q.ContextInput < context || q.ContextInput > context+1 {
				t.Fatalf("input %d want %d, output %d want %d, context %d want %d", q.Input, input, q.Output, output, q.ContextInput, context)
			}
		})
	}
}
