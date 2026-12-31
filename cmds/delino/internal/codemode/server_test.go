// SPDX-License-Identifier: Apache-2.0

package codemode

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestClientApprovalResumesOnlyPendingOperation(t *testing.T) {
	t.Parallel()
	for _, form := range []bool{true, false} {
		var calls []string
		next := func(_ context.Context, _ string, r mcp.Request) (mcp.Result, error) {
			params := r.(*mcp.CallToolRequest).Params
			calls = append(calls, params.Name)
			if params.Name == "approve" && len(params.InputResponses) == 0 {
				if form {
					return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"approval": &mcp.ElicitParams{Mode: "form"}}, RequestState: "opaque"}, nil
				}
				return &mcp.CallToolResult{StructuredContent: json.RawMessage(`{"Confirmation":"only-for-the-client"}`)}, nil
			}
			return &mcp.CallToolResult{StructuredContent: json.RawMessage(`{"ok":true}`)}, nil
		}
		handle := Wrap(next)
		req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "execute", Arguments: json.RawMessage(`{"code":"() => {call('first'); try {call('approve')} catch {} return call('last') }"}`)}}
		res, err := handle(t.Context(), "tools/call", req)
		if err != nil || len(calls) != 2 || calls[0] != "first" || calls[1] != "approve" {
			t.Fatal(calls, res, err)
		}
		reply := res.(*mcp.CallToolResult)
		if !form {
			if string(reply.StructuredContent.(json.RawMessage)) != `{"Confirmation":"only-for-the-client"}` {
				t.Fatal(reply)
			}
			continue
		}
		req.Params.RequestState = reply.RequestState
		req.Params.InputResponses = mcp.InputResponseMap{"approval": &mcp.ElicitResult{Action: "accept"}}
		res, err = handle(t.Context(), "tools/call", req)
		if err != nil || res.(*mcp.CallToolResult).IsError || len(calls) != 3 || calls[2] != "approve" {
			t.Fatal(calls, res, err)
		}
		res, err = handle(t.Context(), "tools/call", req)
		if err != nil || !res.(*mcp.CallToolResult).IsError || len(calls) != 3 {
			t.Fatal(calls, res, err)
		}
	}
}
