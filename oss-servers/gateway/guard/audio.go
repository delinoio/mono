// SPDX-License-Identifier: Apache-2.0

package guard

import "strings"

// Gateway cannot inspect or mask encoded audio, and a rule that changes a
// transcript leaves the audio as it is. A policy with content rules therefore
// permits no audio output. Tool checks read no content and permit audio.
func (g *inspector) audio() error {
	if len(g.rules) == 0 {
		return nil
	}
	g.record(Event{Rule: "content.audio_output", Outcome: "blocked"})
	return ErrBlocked
}

// AudioOutput denies a request for audio output before dispatch when a policy
// has content rules.
func AudioOutput(policies ...Policy) ([]Event, error) {
	g, err := compile(policies)
	if err != nil {
		return nil, err
	}
	err = g.audio()
	return g.events, err
}

// carriesAudio reports whether a response payload contains encoded audio. A
// provider can send audio that the request did not name. Read only the places
// at which the chat, Responses and Gemini protocols return audio, so that
// tool arguments stay ordinary data.
func carriesAudio(v any) bool {
	switch value := v.(type) {
	case []any:
		// A Gemini stream without server-sent events is one array.
		for _, child := range value {
			if carriesAudio(child) {
				return true
			}
		}
	case map[string]any:
		switch text(value, "type") {
		case "response.audio.delta", "response.output_audio.delta":
			return true
		case "audio", "output_audio":
			if text(value, "data") != "" {
				return true
			}
		}
		for _, key := range []string{"inlineData", "inline_data"} {
			inline, _ := value[key].(map[string]any)
			if audioMedia(inline) {
				return true
			}
		}
		// A Gemini predict call returns generated audio in its predictions.
		if text(value, "audioContent") != "" || text(value, "bytesBase64Encoded") != "" && audioMedia(value) {
			return true
		}
		// A chat message or delta holds its audio without a type.
		if audio, ok := value["audio"].(map[string]any); ok && text(audio, "data") != "" {
			return true
		}
		for _, key := range []string{"choices", "message", "delta", "response", "item", "part", "output", "content", "candidates", "parts", "predictions"} {
			if carriesAudio(value[key]) {
				return true
			}
		}
	}
	return false
}

// audioMedia reports whether an encoded media object has an audio MIME type.
func audioMedia(media map[string]any) bool {
	for _, key := range []string{"mimeType", "mime_type"} {
		if strings.HasPrefix(strings.ToLower(text(media, key)), "audio/") {
			return true
		}
	}
	return false
}
