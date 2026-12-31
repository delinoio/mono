// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"errors"
	"testing"
)

func TestContentRulesDenyAudioOutput(t *testing.T) {
	t.Parallel()
	blocked := Event{Rule: "content.audio_output", Outcome: "blocked"}
	for _, p := range []Policy{email, block} {
		events, err := AudioOutput(denied, p)
		if !errors.Is(err, ErrBlocked) || len(events) != 1 || events[0] != blocked {
			t.Fatal(events, err)
		}
	}
	// Tool checks read no content, so audio stays available.
	for _, policies := range [][]Policy{nil, {denied}, {{AllowNames: []string{}}}} {
		if events, err := AudioOutput(policies...); err != nil || events != nil {
			t.Fatal(events, err)
		}
	}

	for name, payload := range map[string]string{
		"chat":              `{"choices":[{"message":{"audio":{"data":"UklGRg==","transcript":"hello"}}}]}`,
		"chat stream":       `data: {"choices":[{"index":0,"delta":{"audio":{"data":"UklGRg=="}}}]}` + "\n\n",
		"responses":         `{"output":[{"type":"message","content":[{"type":"output_audio","data":"UklGRg=="}]}]}`,
		"responses stream":  `data: {"type":"response.output_audio.delta","delta":"UklGRg=="}` + "\n\n",
		"legacy stream":     `data: {"type":"response.audio.delta","delta":"UklGRg=="}` + "\n\n",
		"completed stream":  `data: {"type":"response.completed","response":{"output":[{"type":"audio","data":"UklGRg=="}]}}` + "\n\n",
		"gemini":            `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"audio/L16;rate=24000","data":"UklGRg=="}}]}}]}`,
		"gemini snake case": `data: {"candidates":[{"content":{"parts":[{"inline_data":{"mime_type":"Audio/mpeg","data":"UklGRg=="}}]}}]}` + "\n\n",
		"gemini array":      `[{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"audio/wav","data":"UklGRg=="}}]}}]}]`,
		"predict content":   `{"predictions":[{"audioContent":"UklGRg==","mimeType":"audio/wav"}]}`,
		"predict bytes":     `{"predictions":[{"bytesBase64Encoded":"UklGRg==","mimeType":"audio/wav"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			out, events, err := Response([]byte(payload), block)
			if out != nil || !errors.Is(err, ErrBlocked) || len(events) != 1 || events[0] != blocked {
				t.Fatalf("%s %v %v", out, events, err)
			}
			out, _, err = Response([]byte(payload), denied)
			if err != nil || string(out) != payload {
				t.Fatalf("tool policy changed audio: %s %v", out, err)
			}
		})
	}

	// Input audio, images and tool arguments are not audio output.
	input := `{"messages":[{"content":[{"type":"input_audio","input_audio":{"data":"UklGRg==","format":"wav"}}]}],"contents":[{"parts":[{"inlineData":{"mimeType":"audio/wav","data":"UklGRg=="}}]}]}`
	if out, _, err := Request([]byte(input), block); err != nil || string(out) != input {
		t.Fatalf("denied audio input: %s %v", out, err)
	}
	for _, payload := range []string{
		`{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"UklGRg=="}},{"functionCall":{"name":"save","args":{"audio":{"data":"UklGRg=="}}}}]}}]}`,
		`{"choices":[{"message":{"content":"audio","audio":null}}]}`,
		`{"predictions":[{"bytesBase64Encoded":"UklGRg==","mimeType":"image/png"}]}`,
	} {
		if out, _, err := Response([]byte(payload), block); err != nil || string(out) != payload {
			t.Fatalf("denied ordinary response: %s %v", out, err)
		}
	}
}
