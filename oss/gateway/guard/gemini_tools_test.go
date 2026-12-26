// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"errors"
	"testing"
)

func TestGeminiToolSpellings(t *testing.T) {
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
