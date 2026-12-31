// SPDX-License-Identifier: FSL-1.1-ALv2

package ownsandfake_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

func TestDataPathAdmission(t *testing.T) {
	t.Parallel()
	const orgID = "org-1"
	const apiKey = "test-key"
	ctx := t.Context()
	fake := ownsandfake.New()
	fake.AddOrg(orgID, apiKey)
	client, err := fake.New(orgID, apiKey)
	if err != nil {
		t.Fatal(err)
	}
	sandbox, err := client.CreateSandbox(ctx, &ownsandv1.CreateSandboxRequest{IdempotencyKey: "create-1"})
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := sandbox.GetSandboxId()
	attachError := errors.New("injected Attach error")
	fake.SetExec(nil, func(_ context.Context, _, _ string, _ ownsand.AttachParams) (*ownsand.ExecResult, error) {
		return nil, attachError
	})
	write, err := client.OpenFileWrite(sandboxID, ownsand.FileWriteParams{Path: "/test", WriteID: "write-1"})
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name          string
		state         ownsandv1.SandboxState
		code          connect.Code
		attachAllowed bool
	}{
		{name: "unreachable", state: ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE, code: connect.CodeUnavailable},
		{name: "paused", state: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, code: connect.CodeFailedPrecondition, attachAllowed: true},
		{name: "creating", state: ownsandv1.SandboxState_SANDBOX_STATE_CREATING, code: connect.CodeFailedPrecondition},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake.SetSandboxState(orgID, sandboxID, test.state)
			checkWireError := func(operation string, err error) {
				t.Helper()
				if connect.CodeOf(err) != test.code || !connect.IsWireError(err) {
					t.Errorf("%s returned %v, want wire error %s", operation, err, test.code)
				}
			}

			_, err := client.Exec(ctx, sandboxID, ownsand.ExecParams{})
			checkWireError("Exec", err)
			_, err = client.AttachExec(ctx, sandboxID, "exec-1", ownsand.AttachParams{})
			if test.attachAllowed {
				if !errors.Is(err, attachError) {
					t.Errorf("AttachExec returned %v, want the Attach hook error %v", err, attachError)
				}
			} else {
				checkWireError("AttachExec", err)
			}
			const offset = 17
			next, err := client.ReadFile(ctx, sandboxID, ownsand.FileReadParams{Path: "/test", Offset: offset}, io.Discard)
			checkWireError("ReadFile", err)
			if next != offset {
				t.Errorf("ReadFile returned next offset %d, want %d", next, offset)
			}
			_, err = write.WriteChunk(ctx, 0, []byte("chunk"))
			checkWireError("WriteChunk", err)
			_, err = write.Finish(ctx, 0, nil, 0, 0)
			checkWireError("Finish", err)
		})
	}
}
