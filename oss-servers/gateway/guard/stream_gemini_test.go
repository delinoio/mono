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

func TestGeminiStreamMaskDropsCandidateMetadata(t *testing.T) {
	t.Parallel()
	const first = `{"candidates":[{"index":1,"content":{"parts":[{"text":"demo-"}]},"logprobsResult":{"chosenCandidates":[{"token":"demo-"},{"token":"code"}]},"groundingMetadata":{"groundingSupports":[{"segment":{"text":"demo-"}},{"segment":{"text":"support detail"}}]}}]}`
	const second = `{"candidates":[{"index":1.0,"content":{"parts":[{"text":"code"}]}},{"index":2,"logprobsResult":{"chosenCandidates":[{"token":"other"}]}}]}`
	const last = `{"candidates":[{"index":10e-1,"finishReason":"STOP","logprobs_result":{"top_candidates":[{"candidates":[{"token":"code"}]}]},"grounding_metadata":{"grounding_supports":[{"segment":{"text":"code"}}]},"citationMetadata":{"citationSources":[{"startIndex":0}]},"citation_metadata":{"citation_sources":[{"start_index":0}]}}]}`
	const maskedFirst = `{"candidates":[{"content":{"parts":[{"text":"[REDACTED]"}]},"index":1}]}`
	const maskedSecond = `{"candidates":[{"content":{"parts":[{"text":""}]},"index":1.0},{"index":2,"logprobsResult":{"chosenCandidates":[{"token":"other"}]}}]}`
	const maskedLast = `{"candidates":[{"finishReason":"STOP","index":10e-1}]}`
	for _, stream := range []struct{ name, raw, want string }{
		{"array", "[" + first + "," + second + "," + last + "]", "[" + maskedFirst + "," + maskedSecond + "," + maskedLast + "]"},
		{"SSE", "data: " + first + "\n\ndata: " + second + "\n\ndata: " + last + "\n\n", "data: " + maskedFirst + "\n\ndata: " + maskedSecond + "\n\ndata: " + maskedLast + "\n\n"},
	} {
		t.Run(stream.name, func(t *testing.T) {
			mask := Rule{ID: "example", Pattern: "demo-code", Action: Mask}
			out, events, err := Response([]byte(stream.raw), Policy{Rules: []Rule{mask}})
			if err != nil || string(out) != stream.want || !slices.Equal(events, []Event{{Rule: "example", Outcome: "masked"}}) {
				t.Fatalf("mask result = %q, %v, %v, want %q", out, events, err, stream.want)
			}
			miss := Rule{ID: "absent", Pattern: "unmatched", Action: Mask}
			out, events, err = Response([]byte(stream.raw), Policy{Rules: []Rule{miss}})
			if err != nil || len(events) != 0 || string(out) != stream.raw {
				t.Fatalf("unmatched result = %q, %v, %v", out, events, err)
			}
			block := Rule{ID: "standalone", Pattern: `^support detail$`, Action: Block}
			out, events, err = Response([]byte(stream.raw), Policy{Rules: []Rule{mask, block}})
			if out != nil || !errors.Is(err, ErrBlocked) || !slices.Contains(events, Event{Rule: "standalone", Outcome: "blocked"}) {
				t.Fatalf("block result = %q, %v, %v", out, events, err)
			}
		})
	}
}

func TestGeminiStreamMaskDropsThoughtMetadata(t *testing.T) {
	t.Parallel()
	const raw = `[{"candidates":[{"content":{"parts":[{"text":"Answer."},{"text":"demo-","thought":true}]}}]},{"candidates":[{"content":{"parts":[{"text":"code","thought":true}]},"logprobsResult":{"chosenCandidates":[{"token":"demo-"},{"token":"code"}]}}]}]`
	const want = `[{"candidates":[{"content":{"parts":[{"text":"Answer."},{"text":"[REDACTED]","thought":true}]}}]},{"candidates":[{"content":{"parts":[{"text":"","thought":true}]}}]}]`
	policy := Policy{Rules: []Rule{{ID: "example", Pattern: "demo-code", Action: Mask}}}
	out, events, err := Response([]byte(raw), policy)
	if err != nil || string(out) != want || !slices.Equal(events, []Event{{Rule: "example", Outcome: "masked"}}) {
		t.Fatalf("mask result = %q, %v, %v, want %q", out, events, err, want)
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
