// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestMCPWaitSessionReturnsDuringCredentialPublication(t *testing.T) {
	f := newFixture(t)
	rotation := newRotationFixture(t, func(_ *rotationFixture, _ string, _ int) string {
		return tokenResponse(f.srv.AccessToken, "rt-1", 3600)
	})
	f.env[EnvConfigDir] = rotation.store.Dir
	ctx, client := startMCPCommand(t, f)
	contended, stopObserving := credstore.ObserveLockContention(rotation.store.Dir)
	t.Cleanup(stopObserving)

	lock, err := os.OpenFile(filepath.Join(rotation.store.Dir, credstore.LockFileName), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}

	const toolBudget = 3 * time.Second
	const procedure = sandrunv1connect.DevSessionServiceGetDevSessionProcedure
	// The fake validates the ID like sandrun-api, so an unknown session needs a valid UUID v7.
	// The tool deadline is real time, so give the refresh a generous budget:
	// the test releases the deadline only after it observed the blocked
	// publication below, and the budget only bounds how long a starved
	// runner may take to reach that step.
	args := map[string]any{"session_id": "018f0000-0000-7000-8000-0000000000aa", "wait_seconds": int(toolBudget / time.Second)}
	type toolReply struct {
		res *mcp.CallToolResult
		err error
	}
	replied := make(chan toolReply, 1)
	start := time.Now()
	go func() {
		res, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "wait_session", Arguments: args})
		replied <- toolReply{res, err}
	}()

	// The refresh takes the store lock only to publish its result with
	// SaveIfCurrent, after the issuer reply arrived and was decoded. A failed
	// attempt on the held lock therefore proves the refresh succeeded and
	// that the publication is blocked, before the tool deadline can expire.
	select {
	case <-contended:
	case r := <-replied:
		t.Fatalf("wait_session returned before the refresh reached the blocked publication: result = %+v, error = %v", r.res, r.err)
	case <-ctx.Done():
		t.Fatalf("the refresh did not reach the blocked publication: %v", ctx.Err())
	}
	if elapsed := time.Since(start); elapsed >= toolBudget {
		t.Fatalf("the refresh reached the blocked publication after %v, past the tool deadline", elapsed)
	}
	rotation.assertCalls("rt-0")

	var got string
	select {
	case r := <-replied:
		if r.err != nil {
			t.Fatalf("call wait_session: %v", r.err)
		}
		if !r.res.IsError || len(r.res.Content) != 1 {
			t.Fatalf("wait_session result = %+v, want one tool error", r.res)
		}
		text, ok := r.res.Content[0].(*mcp.TextContent)
		if !ok {
			t.Fatalf("wait_session error content has type %T, want *mcp.TextContent", r.res.Content[0])
		}
		got = text.Text
	case <-ctx.Done():
		t.Fatalf("wait_session did not return at its deadline while the store was locked: %v", ctx.Err())
	}
	if !strings.HasPrefix(got, "deadline_exceeded:") {
		t.Fatalf("wait with the store locked = %q, want deadline_exceeded", got)
	}
	rotation.assertCalls("rt-0")
	rotation.assertStored("rt-0", "expired")
	if got := f.srv.Calls(procedure); got != 0 {
		t.Fatalf("expired wait sent %d RPCs", got)
	}

	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	args["wait_seconds"] = 0
	if got := mcpCommandToolError(t, ctx, client, "wait_session", args); !strings.HasPrefix(got, "not_found:") {
		t.Fatalf("lookup after unlocking the store = %q, want not_found from SandRun", got)
	}
	rotation.assertCalls("rt-0")
	rotation.assertStored("rt-1", f.srv.AccessToken)
	if got := f.srv.Calls(procedure); got != 1 {
		t.Errorf("GetDevSession calls = %d, want one from the live lookup", got)
	}
}
