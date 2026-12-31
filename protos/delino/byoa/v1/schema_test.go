// SPDX-License-Identifier: Apache-2.0

package byoav1_test

import (
	"regexp"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

var files = []protoreflect.FileDescriptor{
	byoav1.File_delino_byoa_v1_agent_proto,
	byoav1.File_delino_byoa_v1_run_proto,
	byoav1.File_delino_byoa_v1_wire_proto,
}

// Every enum has a zero value named <ENUM>_UNSPECIFIED.
func TestEnumsHaveUnspecifiedZeroValue(t *testing.T) {
	t.Parallel()
	for _, file := range files {
		for i := range file.Enums().Len() {
			enum := file.Enums().Get(i)
			zero := enum.Values().ByNumber(0)
			if zero == nil || !strings.HasSuffix(string(zero.Name()), "_UNSPECIFIED") {
				t.Errorf("enum %s has no _UNSPECIFIED zero value", enum.FullName())
			}
		}
	}
}

// No message has a field for a credential.
func TestNoCredentialFields(t *testing.T) {
	t.Parallel()
	credential := regexp.MustCompile(`token|secret|password|credential|api_key|auth_json`)
	for _, file := range files {
		for i := range file.Messages().Len() {
			fields := file.Messages().Get(i).Fields()
			for j := range fields.Len() {
				if field := fields.Get(j); credential.MatchString(string(field.Name())) {
					t.Errorf("field %s looks like a credential", field.FullName())
				}
			}
		}
	}
}

// Every case of the two envelopes keeps its case through one JSON line.
func TestEnvelopeCasesRoundTrip(t *testing.T) {
	t.Parallel()
	for _, envelope := range []proto.Message{&byoav1.ClientMessage{}, &byoav1.ServerMessage{}} {
		oneof := envelope.ProtoReflect().Descriptor().Oneofs().Get(0)
		for i := range oneof.Fields().Len() {
			field := oneof.Fields().Get(i)
			t.Run(string(field.FullName()), func(t *testing.T) {
				message := envelope.ProtoReflect().New()
				message.Set(field, message.NewField(field))
				line, err := protojson.Marshal(message.Interface())
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(line), "\n") {
					t.Fatalf("message is not one line: %s", line)
				}
				decoded := envelope.ProtoReflect().New()
				if err := protojson.Unmarshal(line, decoded.Interface()); err != nil {
					t.Fatal(err)
				}
				if got := decoded.WhichOneof(oneof); got == nil || got.Name() != field.Name() {
					t.Fatalf("decoded case %v, want %s", got, field.Name())
				}
			})
		}
	}
}

// The reader options of the contract accept the messages of a newer minor
// version: an unknown field, enum value or message case is not an error.
func TestNewerMinorVersionIsReadable(t *testing.T) {
	t.Parallel()
	options := protojson.UnmarshalOptions{DiscardUnknown: true}

	status := &byoav1.AgentStatus{}
	if err := options.Unmarshal([]byte(`{"agent":"AGENT_FUTURE","version":"1.2.3","futureField":{"a":[1]},"capabilities":["AGENT_CAPABILITY_FUTURE","AGENT_CAPABILITY_LOGOUT"]}`), status); err != nil {
		t.Fatal(err)
	}
	if status.GetAgent() != byoav1.Agent_AGENT_UNSPECIFIED || status.GetVersion() != "1.2.3" {
		t.Errorf("unexpected status: %v", status)
	}
	if got := status.GetCapabilities(); len(got) != 1 || got[0] != byoav1.AgentCapability_AGENT_CAPABILITY_LOGOUT {
		t.Errorf("capabilities = %v, want only LOGOUT", got)
	}

	request := &byoav1.ClientMessage{}
	if err := options.Unmarshal([]byte(`{"id":"7","futureRequest":{}}`), request); err != nil {
		t.Fatal(err)
	}
	if request.GetId() != "7" || request.GetRequest() != nil {
		t.Errorf("unexpected request: %v", request)
	}
}

func TestToolCallWorkingDirectoryRoundTrip(t *testing.T) {
	t.Parallel()
	want := &byoav1.ToolCall{
		WorkingDirectory:           "/work/outside",
		WorkingDirectoryOutsideRun: true,
	}
	line, err := protojson.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	got := &byoav1.ToolCall{}
	if err := protojson.Unmarshal(line, got); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(got, want) {
		t.Fatalf("tool call = %v, want %v", got, want)
	}
}
