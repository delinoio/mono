// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func chatContentFrame(index int, delta string) string {
	return fmt.Sprintf("data: {\"choices\":[{\"index\":%d,\"delta\":%s}]}\r\n\r\n", index, delta)
}

func TestStreamChatContentAssembly(t *testing.T) {
	t.Parallel()
	mask := Policy{Rules: []Rule{
		{ID: "secret", Pattern: "restricted", Action: Mask},
		{ID: "marker", Pattern: `^\[REDACTED\]$`, Action: Block},
	}}
	for _, tt := range []struct {
		name   string
		deltas [2]string
		masked [2]string
	}{
		{
			name: "list answer",
			deltas: [2]string{
				`{"content":[{"type":"text","text":"re"},{"type":"text","text":"stric"}]}`,
				`{"content":[{"type":"text","text":"ted"}]}`,
			},
			masked: [2]string{
				`{"content":[{"type":"text","text":"[REDACTED]"},{"type":"text","text":""}]}`,
				`{"content":[{"type":"text","text":""}]}`,
			},
		},
		{
			name: "list reasoning",
			deltas: [2]string{
				`{"content":[{"type":"thinking","thinking":[{"type":"text","text":"restric"}]}]}`,
				`{"content":[{"type":"thinking","thinking":[{"type":"text","text":"ted"}],"closed":true},{"type":"text","text":"answer"}]}`,
			},
			masked: [2]string{
				`{"content":[{"type":"thinking","thinking":[{"type":"text","text":"[REDACTED]"}]}]}`,
				`{"content":[{"type":"thinking","thinking":[{"type":"text","text":""}],"closed":true},{"type":"text","text":"answer"}]}`,
			},
		},
		{
			name: "list to string answer",
			deltas: [2]string{
				`{"content":[{"type":"thinking","thinking":[],"closed":true},{"type":"text","text":"restric"}]}`,
				`{"content":"ted"}`,
			},
			masked: [2]string{
				`{"content":[{"type":"thinking","thinking":[],"closed":true},{"type":"text","text":"[REDACTED]"}]}`,
				`{"content":""}`,
			},
		},
		{
			name: "list to reasoning content",
			deltas: [2]string{
				`{"content":[{"type":"thinking","thinking":[{"type":"text","text":"restric"}]}]}`,
				`{"reasoning_content":"ted"}`,
			},
			masked: [2]string{
				`{"content":[{"type":"thinking","thinking":[{"type":"text","text":"[REDACTED]"}]}]}`,
				`{"reasoning_content":""}`,
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw := []byte(chatContentFrame(0, tt.deltas[0]) + chatContentFrame(0, tt.deltas[1]) + "data: [DONE]\r\n\r\n")
			out, events, err := Response(raw, block)
			if out != nil || err != ErrBlocked || len(events) != 1 || events[0].Rule != "secret" {
				t.Fatalf("block returned %q, %v, %v", out, events, err)
			}
			out, events, err = Response(raw, mask)
			if err != nil || len(events) != 1 || events[0].Rule != "secret" {
				t.Fatalf("mask returned %q, %v, %v", out, events, err)
			}
			frames := strings.Split(string(out), "\n\n")
			if len(frames) != 4 || frames[2] != "data: [DONE]" || frames[3] != "" {
				t.Fatalf("mask changed stream structure: %q", out)
			}
			for i, delta := range tt.masked {
				got, err := parseFrame(frames[i])
				want, wantErr := parseFrame(chatContentFrame(0, delta))
				if err != nil || wantErr != nil || !reflect.DeepEqual(got.data, want.data) {
					t.Fatalf("frame %d: got %q, want delta %s", i, frames[i], delta)
				}
			}
		})
	}
}

func TestStreamChatContentPassThrough(t *testing.T) {
	t.Parallel()
	first := chatContentFrame(0, `{"content":[{"type":"thinking","thinking":[{"type":"text","text":"restric"}]}]}`)
	last := `{"content":[{"type":"text","text":"ted"},{"type":"image_url","image_url":"https://example.test/image.png"}]}`
	anchor := Policy{Rules: []Rule{{ID: "anchor", Pattern: "^restric$", Action: Block}}}
	for _, tt := range []struct {
		name   string
		stream string
		policy Policy
	}{
		{"separate choices", first + chatContentFrame(1, `{"reasoning_content":"ted"}`), block},
		{"separate answer and reasoning", first + chatContentFrame(0, last), block},
		{"fragment-only rule", first + chatContentFrame(0, `{"reasoning_content":"ted"}`), anchor},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw := []byte(tt.stream + "data: [DONE]\r\n\r\n")
			if out, events, err := Response(raw, tt.policy); err != nil || len(events) != 0 || !bytes.Equal(raw, out) {
				t.Fatalf("expected original bytes, got %q, %v, %v", out, events, err)
			}
		})
	}
}

func TestStreamChatUnknownContentChunk(t *testing.T) {
	t.Parallel()
	for _, chunk := range []string{
		`{"type":"future","text":"sample"}`,
		`{"type":"thinking","thinking":[{"type":"future","text":"sample"}]}`,
	} {
		raw := []byte(chatContentFrame(0, `{"content":[`+chunk+`],"tool_calls":[{"index":0,"function":{"name":"forecast"}}]}`))
		if out, _, err := Response(raw, block); out != nil || err != ErrPayload {
			t.Fatalf("unknown content type: got %q, %v", out, err)
		}
		allow := Policy{AllowNames: []string{"forecast"}}
		if out, events, err := Response(raw, allow); err != nil || len(events) != 0 || !bytes.Equal(raw, out) {
			t.Fatalf("tool-only policy changed stream: %q, %v, %v", out, events, err)
		}
		deny := Policy{DenyNames: []string{"forecast"}}
		if out, events, err := Response(raw, deny); out != nil || err != ErrBlocked || len(events) != 1 || events[0].Rule != "tool.deny_name" {
			t.Fatalf("tool denial returned %q, %v, %v", out, events, err)
		}
	}
}
