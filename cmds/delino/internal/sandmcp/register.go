// SPDX-License-Identifier: Apache-2.0

// Package sandmcp adds hosted Sand operations to the shared Code Mode catalog.
// Only service selection and organization are fixed at server startup.
package sandmcp

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/delinoio/mono/cmds/delino/internal/sandapi"
	"github.com/delinoio/mono/cmds/delino/internal/signin"
)

func Register(s *mcp.Server, c sandapi.Config) {
	switch c.Service {
	case signin.OwnSand:
		registerOwnSand(s, c)
	case signin.SandCrew:
		registerCrew(s, c)
	case signin.SandFlow:
		registerFlow(s, c)
	}
}

func invalid(err error) error { return connect.NewError(connect.CodeInvalidArgument, err) }

func invalidInput(msg string) error { return invalid(errors.New(msg)) }

func add[I, O any](s *mcp.Server, tool *mcp.Tool, call func(context.Context, I) (O, error)) {
	mcp.AddTool(s, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in I) (*mcp.CallToolResult, O, error) {
		ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
		defer cancel()
		out, err := call(ctx, in)
		return nil, out, err
	})
}

// Use the wire contract for result discovery. The generated Go structs
// have internal oneof interfaces and their encoding/json representation
// differs from protobuf JSON (notably enums and 64-bit integers).
func resultSchema(d protoreflect.MessageDescriptor, depth int) map[string]any {
	properties := map[string]any{}
	for i := range d.Fields().Len() {
		f := d.Fields().Get(i)
		kind := "string"
		switch f.Kind() {
		case protoreflect.BoolKind:
			kind = "boolean"
		case protoreflect.Int32Kind, protoreflect.Uint32Kind, protoreflect.Sint32Kind, protoreflect.Fixed32Kind, protoreflect.Sfixed32Kind:
			kind = "integer"
		case protoreflect.FloatKind, protoreflect.DoubleKind:
			kind = "number"
		case protoreflect.MessageKind:
			switch f.Message().FullName() {
			case "google.protobuf.Timestamp", "google.protobuf.Duration":
			default:
				kind = "object"
			}
		}
		field := map[string]any{"type": kind}
		if kind == "object" && !f.IsMap() && depth > 0 {
			field = resultSchema(f.Message(), depth-1)
		}
		if f.IsList() {
			field = map[string]any{"type": "array", "items": field}
		}
		properties[string(f.Name())] = field
	}
	return map[string]any{"type": "object", "properties": properties}
}

func rpc[I any, O proto.Message](s *mcp.Server, name, description string, call func(context.Context, I) (O, error)) {
	var zero O
	t := &mcp.Tool{Name: name, Description: description, OutputSchema: resultSchema(zero.ProtoReflect().Descriptor(), 3)}
	add(s, t, func(ctx context.Context, in I) (json.RawMessage, error) {
		result, err := call(ctx, in)
		if err != nil {
			return nil, err
		}
		return protojson.MarshalOptions{UseProtoNames: true, EmitDefaultValues: true}.Marshal(result)
	})
}

type Page struct {
	Size  int32  `json:"page_size,omitempty"`
	Token string `json:"page_token,omitempty"`
}
