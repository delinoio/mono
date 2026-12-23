// SPDX-License-Identifier: Apache-2.0

package sandcrewv1_test

import (
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// The size of a resource link keeps its presence through protobuf JSON: a size
// of 0 is not an absent size. The literal lines pin the `size` key that stored
// event logs hold.
func TestResourceLinkSizeKeepsPresence(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		member string
		size   *int64
	}{
		"size":   {member: `,"size":"2048"`, size: proto.Int64(2048)},
		"zero":   {member: `,"size":"0"`, size: proto.Int64(0)},
		"absent": {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			want := &sandcrewv1.BridgeEvent{Sequence: 3, Event: &sandcrewv1.BridgeEvent_AgentMessageChunk{
				AgentMessageChunk: &sandcrewv1.ContentChunk{Content: &sandcrewv1.ContentBlock{
					Block: &sandcrewv1.ContentBlock_ResourceLink{ResourceLink: &sandcrewv1.ResourceLink{
						Uri:  "file:///workspace/a.go",
						Name: "a.go",
						Size: tc.size,
					}},
				}},
			}}
			encoded, err := protojson.Marshal(want)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			stored := `{"sequence":"3","agentMessageChunk":{"content":{"resourceLink":{"uri":"file:///workspace/a.go","name":"a.go"` + tc.member + `}}}}`

			// proto.Equal tells an unset optional field from a zero value.
			for source, line := range map[string][]byte{"encoded": encoded, "stored": []byte(stored)} {
				var decoded sandcrewv1.BridgeEvent
				if err := protojson.Unmarshal(line, &decoded); err != nil {
					t.Fatalf("unmarshal the %s line: %v", source, err)
				}
				if !proto.Equal(want, &decoded) {
					t.Fatalf("%s line %s:\n got %v\nwant %v", source, line, &decoded, want)
				}
			}
		})
	}
}
