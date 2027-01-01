// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"errors"
	"slices"
	"testing"
)

func TestGeminiStreamContent(t *testing.T) {
	t.Parallel()
	const first = `{"candidates":[{"index":1,"content":{"parts":[{"text":"Contact: demo@"},{"text":"Summary.","thought":true}]}}]}`
	const second = `{"candidates":[{"index":10e-1,"content":{"parts":[{"text":"example.invalid; thanks."}]},"finishReason":"STOP"}]}`
	const maskedFirst = `{"candidates":[{"content":{"parts":[{"text":"Contact: [REDACTED]"},{"text":"Summary.","thought":true}]},"index":1}]}`
	const maskedSecond = `{"candidates":[{"content":{"parts":[{"text":"; thanks."}]},"finishReason":"STOP","index":10e-1}]}`
	for name, encode := range map[string]func(string, string) string{
		"array": func(first, second string) string { return " [\n" + first + ",\n" + second + "\n] \n" },
		"SSE":   func(first, second string) string { return "data: " + first + "\n\ndata: " + second + "\n\n" },
	} {
		t.Run(name, func(t *testing.T) {
			raw := encode(first, second)
			const email = `demo@example\.invalid`
			for _, action := range []Action{Block, Mask} {
				policy := Policy{Rules: []Rule{
					{ID: "email", Pattern: email, Action: action},
					{ID: "marker", Pattern: `\[REDACTED\]`, Action: Block},
				}}
				out, events, err := Response([]byte(raw), policy)
				if action == Block {
					if !errors.Is(err, ErrBlocked) || out != nil || !slices.Equal(events, []Event{{Rule: "email", Outcome: "blocked"}}) {
						t.Errorf("block result = %q, %v, %v", out, events, err)
					}
					continue
				}
				want := encode(maskedFirst, maskedSecond)
				if name == "array" {
					want = "[" + maskedFirst + "," + maskedSecond + "]"
				}
				if err != nil || string(out) != want || !slices.Equal(events, []Event{{Rule: "email", Outcome: "masked"}}) {
					t.Fatalf("mask result = %q, %v, %v, want %q", out, events, err, want)
				}
			}
			for _, body := range []string{raw, " " + first + "\n"} {
				policy := Policy{Rules: []Rule{{ID: "absent", Pattern: "unmatched", Action: Block}}}
				out, events, err := Response([]byte(body), policy)
				if err != nil || len(events) != 0 || string(out) != body {
					t.Fatalf("unmatched result = %q, %v, %v, want %q", out, events, err, body)
				}
			}
			policy := Policy{Rules: []Rule{{ID: "part", Pattern: `^example\.invalid; thanks\.$`, Action: Block}}}
			if out, _, err := Response([]byte(raw), policy); out != nil || !errors.Is(err, ErrBlocked) {
				t.Fatalf("original part result = %q, %v", out, err)
			}
		})
	}
}

func TestGeminiStreamSeparateText(t *testing.T) {
	t.Parallel()
	const raw = `[{"candidates":[{"index":0,"content":{"parts":[{"text":"red"}]}}]},` +
		`{"candidates":[{"index":1,"content":{"parts":[{"text":"wood"}]}},{"index":0,"content":{"parts":[{"text":"wood","thought":true}]}}]}]`
	policy := Policy{Rules: []Rule{{ID: "word", Pattern: "redwood", Action: Block}}}
	out, events, err := Response([]byte(raw), policy)
	if err != nil || len(events) != 0 || string(out) != raw {
		t.Fatalf("separate text result = %q, %v, %v", out, events, err)
	}
}

func TestGeminiStreamCandidateIndexes(t *testing.T) {
	t.Parallel()
	policy := Policy{DenyNames: []string{"unused"}}
	for _, index := range []string{`"1"`, `null`, `2147483648`, `1.00000000000000001`, `1e-99999`} {
		frame := `{"candidates":[{"index":` + index + `}]}`
		for _, raw := range []string{"[" + frame + "]", "data: " + frame + "\n\n"} {
			if out, _, err := Response([]byte(raw), policy); out != nil || !errors.Is(err, ErrPayload) {
				t.Errorf("invalid index %s: result = %q, %v", index, out, err)
			}
		}
	}
}
