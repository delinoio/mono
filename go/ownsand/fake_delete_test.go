// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestFakeDeleteSandbox checks that the fake applies a delete before it
// chooses the reply shape: emptyDelete only drops the sandbox from the reply,
// and an unknown ID fails with not_found whichever way the flag is set.
func TestFakeDeleteSandbox(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		emptyDelete bool
		unknownID   bool
		wantCode    connect.Code // Zero means success.
		wantReply   bool         // Whether the reply carries the sandbox.
	}{
		{name: "valid delete with the flag off", wantReply: true},
		{name: "valid delete with the flag on", emptyDelete: true},
		{name: "unknown ID with the flag off", unknownID: true, wantCode: connect.CodeNotFound},
		{name: "unknown ID with the flag on", emptyDelete: true, unknownID: true, wantCode: connect.CodeNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t)
			cp.emptyDelete = tc.emptyDelete
			f := &fakeSandboxes{cp: cp}
			id := cp.sandboxID
			if tc.unknownID {
				id = mustID(t)
			}
			resp, err := f.DeleteSandbox(context.Background(), connect.NewRequest(&ownsandv1.DeleteSandboxRequest{SandboxId: id}))
			if code := connect.CodeOf(err); tc.wantCode != 0 {
				if code != tc.wantCode || resp != nil {
					t.Fatalf("DeleteSandbox = (%v, %v), want code %v", resp, err, tc.wantCode)
				}
			} else {
				if err != nil {
					t.Fatalf("DeleteSandbox: %v", err)
				}
				if got := resp.Msg.GetSandbox() != nil; got != tc.wantReply {
					t.Fatalf("reply carries a sandbox = %t, want %t", got, tc.wantReply)
				}
				if tc.wantReply && resp.Msg.GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
					t.Fatalf("reply state = %v, want DELETED", resp.Msg.GetSandbox().GetState())
				}
			}
			cp.mu.Lock()
			state := cp.state
			cp.mu.Unlock()
			wantState := ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
			if !tc.unknownID {
				wantState = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
			}
			if state != wantState {
				t.Fatalf("server sandbox state = %v, want %v", state, wantState)
			}
		})
	}
}
