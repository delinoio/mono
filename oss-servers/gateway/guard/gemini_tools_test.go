// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

func TestGeminiToolSpellings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tool     string
		spelling [2]string
		payloads []string
	}{
		{"googleSearch", [2]string{"googleSearch", "google_search"}, []string{
			`{"tools":[{"googleSearch":{}}]}`,
			`{"tools":[{"google_search":{}}]}`,
			`{"generateContentRequest":{"tools":[{"google_search":{}}]}}`,
		}},
		{"urlContext", [2]string{"urlContext", "url_context"}, []string{
			`{"tools":[{"urlContext":{}}]}`,
			`{"tools":[{"url_context":{}}]}`,
		}},
		{"codeExecution", [2]string{"codeExecution", "code_execution"}, []string{
			`{"tools":[{"codeExecution":{}}]}`,
			`{"tools":[{"code_execution":{}}]}`,
			`{"contents":[{"parts":[{"executableCode":{"code":"1"}}]}]}`,
			`{"contents":[{"parts":[{"executable_code":{"code":"1"}}]}]}`,
		}},
	} {
		for _, payload := range tc.payloads {
			for _, listed := range tc.spelling {
				for _, policy := range []Policy{{DenyNames: []string{listed}}, {DenyTypes: []string{listed}}} {
					out, events, err := Request([]byte(payload), policy)
					if !errors.Is(err, ErrBlocked) || out != nil || len(events) != 1 || events[0].Tool != tc.tool {
						t.Fatal(payload, policy, events, err)
					}
				}
				policy := Policy{AllowNames: []string{listed}, AllowTypes: []string{listed}}
				out, _, err := Request([]byte(payload), policy)
				if err != nil || !bytes.Equal(out, []byte(payload)) {
					t.Fatal(payload, listed, err)
				}
			}
			out, events, err := Request([]byte(payload), Policy{AllowNames: []string{"read"}})
			if !errors.Is(err, ErrBlocked) || out != nil || len(events) != 1 || events[0].Tool != tc.tool {
				t.Fatal(payload, events, err)
			}
		}
	}
	// A custom function keeps its exact name.
	payload := []byte(`{"tools":[{"functionDeclarations":[{"name":"google_search"}]}]}`)
	if _, _, err := Request(payload, Policy{DenyNames: []string{"googleSearch"}}); err != nil {
		t.Fatal(err)
	}
}

func TestGeminiServerToolCalls(t *testing.T) {
	t.Parallel()
	for _, tool := range []struct {
		kind, camel, snake string
	}{
		{"GOOGLE_SEARCH_WEB", "googleSearch", "google_search"},
		{"GOOGLE_SEARCH_IMAGE", "googleSearch", "google_search"},
		{"URL_CONTEXT", "urlContext", "url_context"},
		{"GOOGLE_MAPS", "googleMaps", "google_maps"},
		{"FILE_SEARCH", "fileSearch", "file_search"},
		{"MEDIA_PROCESSING", "mediaProcessing", "media_processing"},
	} {
		t.Run(tool.kind, func(t *testing.T) {
			for _, callField := range []string{"toolCall", "tool_call"} {
				for _, typeField := range []string{"toolType", "tool_type"} {
					part := `{"` + callField + `":{"` + typeField + `":"` + tool.kind + `","id":"call-1","args":{"toolCall":{"toolType":"INERT"}}}}`
					unary := `{"candidates":[{"content":{"parts":[` + part + `]},"finishReason":"STOP"}]}`
					for _, path := range []struct {
						name, body string
						check      func([]byte, ...Policy) ([]byte, []Event, error)
					}{
						{"history", `{"contents":[{"role":"model","parts":[` + part + `]}]}`, Request},
						{"wrapped history", `{"generateContentRequest":{"model":"models/code","contents":[{"parts":[` + part + `]}]}}`, Request},
						{"unary", unary, Response},
						{"stream", "data: " + unary + "\r\n\r\n", Response},
					} {
						t.Run(callField+"/"+typeField+"/"+path.name, func(t *testing.T) {
							checkGeminiServerToolPolicies(t, []byte(path.body), tool.camel, tool.snake, path.check)
						})
					}
				}
			}
		})
	}
}

func checkGeminiServerToolPolicies(t *testing.T, body []byte, canonical, alias string, check func([]byte, ...Policy) ([]byte, []Event, error)) {
	t.Helper()
	for _, spelling := range []string{canonical, alias} {
		policy := Policy{AllowNames: []string{spelling}, AllowTypes: []string{spelling}}
		out, events, err := check(body, policy)
		if err != nil || !bytes.Equal(out, body) || len(events) != 0 {
			t.Fatalf("allow %q: got %q, %v, %v", spelling, out, events, err)
		}
		for _, denial := range []struct {
			rule   string
			policy Policy
		}{
			{"tool.deny_name", Policy{DenyNames: []string{spelling}}},
			{"tool.deny_type", Policy{DenyTypes: []string{spelling}}},
			{"tool.allow_name", Policy{AllowNames: []string{}}},
			{"tool.allow_type", Policy{AllowTypes: []string{}}},
		} {
			want := []Event{{Rule: denial.rule, Tool: canonical, Outcome: "blocked"}}
			out, events, err := check(body, denial.policy)
			if !errors.Is(err, ErrBlocked) || out != nil || !slices.Equal(events, want) {
				t.Fatalf("%s with %q: got %q, %v, %v", denial.rule, spelling, out, events, err)
			}
		}
	}
}

func TestGeminiServerToolCallUnverifiable(t *testing.T) {
	t.Parallel()
	for _, call := range []string{
		`{"toolType":"FUTURE_TOOL"}`,
		`{"tool_type":"TOOL_TYPE_UNSPECIFIED"}`,
		`{}`,
		`{"toolType":2}`,
		`{"tool_type":null}`,
		`{"toolType":"URL_CONTEXT","tool_type":"FILE_SEARCH"}`,
		`[]`,
	} {
		body := []byte(`{"contents":[{"parts":[{"tool_call":` + call + `}]}]}`)
		out, events, err := Request(body, Policy{DenyTypes: []string{"urlContext"}})
		if !errors.Is(err, ErrPayload) || out != nil || len(events) != 0 {
			t.Errorf("%s with tool policy: got %q, %v, %v", call, out, events, err)
		}
		out, events, err = Request(body, Policy{Rules: []Rule{{ID: "secret", Pattern: "secret", Action: Block}}})
		if err != nil || !bytes.Equal(out, body) || len(events) != 0 {
			t.Errorf("%s with content policy: got %q, %v, %v", call, out, events, err)
		}
	}
}

func TestGeminiServerToolResponse(t *testing.T) {
	t.Parallel()
	body := []byte(`{"contents":[{"parts":[{"toolResponse":{"toolType":"URL_CONTEXT","id":"call-1","response":{}}}]}]}`)
	out, events, err := Request(body, Policy{DenyTypes: []string{"urlContext"}})
	if err != nil || !bytes.Equal(out, body) || len(events) != 0 {
		t.Fatalf("got %q, %v, %v", out, events, err)
	}
}

func TestGeminiServerToolTypeContentPolicy(t *testing.T) {
	t.Parallel()
	for _, fields := range []struct {
		call, kind, allowed string
	}{
		{"toolCall", "toolType", "urlContext"},
		{"tool_call", "tool_type", "url_context"},
	} {
		t.Run(fields.call, func(t *testing.T) {
			part := `{"` + fields.call + `":{"` + fields.kind + `":"URL_CONTEXT","args":{"` + fields.kind + `":"private"}}}`
			unary := `{"candidates":[{"content":{"role":"model","parts":[` + part + `]},"finishReason":"STOP"}]}`
			toolPolicy := Policy{AllowTypes: []string{fields.allowed}}
			maskType := Policy{Rules: []Rule{{ID: "enum", Pattern: "^URL_CONTEXT$", Action: Mask}}}
			maskArgs := Policy{Rules: []Rule{{ID: "private", Pattern: "^private$", Action: Mask}}}
			for _, response := range []struct{ name, body string }{
				{"unary", unary},
				{"stream", "data: " + unary + "\n\n"},
			} {
				t.Run(response.name, func(t *testing.T) {
					body := []byte(response.body)
					out, events, err := Response(body, toolPolicy, maskType)
					want := []Event{{Rule: "enum", Outcome: "blocked"}}
					if !errors.Is(err, ErrBlocked) || out != nil || !slices.Equal(events, want) {
						t.Errorf("mask on response type: got %q, %v, %v", out, events, err)
					}

					out, events, err = Response(body, toolPolicy, maskArgs)
					want = []Event{{Rule: "private", Outcome: "masked"}}
					if err != nil || !slices.Equal(events, want) || bytes.Contains(out, []byte(`"private"`)) || !bytes.Contains(out, []byte(`"[REDACTED]"`)) {
						t.Fatalf("mask on argument: got %q, %v, %v", out, events, err)
					}
					var responsePayload struct {
						Candidates []struct{ Content json.RawMessage }
					}
					if err := json.Unmarshal(bytes.TrimPrefix(out, []byte("data: ")), &responsePayload); err != nil || len(responsePayload.Candidates) != 1 {
						t.Fatalf("decode released response %q: %v", out, err)
					}
					replay := []byte(`{"contents":[` + string(responsePayload.Candidates[0].Content) + `]}`)
					out, events, err = Request(replay, toolPolicy, maskArgs)
					if err != nil || !bytes.Equal(out, replay) || len(events) != 0 {
						t.Fatalf("replay masked arguments: got %q, %v, %v", out, events, err)
					}
					out, events, err = Request(replay, toolPolicy, maskType)
					want = []Event{{Rule: "enum", Outcome: "blocked"}}
					if !errors.Is(err, ErrBlocked) || out != nil || !slices.Equal(events, want) {
						t.Errorf("mask on replayed type: got %q, %v, %v", out, events, err)
					}
				})
			}
		})
	}
}
