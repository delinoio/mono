// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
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

// publicationShutdown starts a refresh that the held store lock blocks at its
// publication, and ends the MCP session while the publication is blocked. It
// returns the exit report of the command and the lock; the caller decides when
// to release the lock.
func publicationShutdown(t *testing.T, f *fixture, rotation *rotationFixture) (*mcpExit, *os.File) {
	t.Helper()
	f.env[EnvConfigDir] = rotation.store.Dir
	ctx, client, exit := startMCPCommandExit(t, f)
	contended, stopObserving := credstore.ObserveLockContention(rotation.store.Dir)
	t.Cleanup(stopObserving)

	lock, err := os.OpenFile(filepath.Join(rotation.store.Dir, credstore.LockFileName), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}

	// The server waits for its active tool calls when the input ends, so the
	// call must return at its own deadline before the session ends.
	args := map[string]any{"session_id": "018f0000-0000-7000-8000-0000000000aa", "wait_seconds": 1}
	replied := make(chan struct{})
	go func() {
		defer close(replied)
		_, _ = client.CallTool(ctx, &mcp.CallToolParams{Name: "wait_session", Arguments: args})
	}()
	select {
	case <-contended:
	case <-ctx.Done():
		t.Fatalf("the refresh did not reach the blocked publication: %v", ctx.Err())
	}
	rotation.assertCalls("rt-0")
	select {
	case <-replied:
	case <-ctx.Done():
		t.Fatalf("wait_session did not return at its deadline: %v", ctx.Err())
	}

	// End the input like a client that exits, while the publication is blocked.
	if err := client.Close(); err != nil {
		t.Logf("close the MCP session: %v", err)
	}
	return exit, lock
}

func TestMCPShutdownPublishesRefreshedCredential(t *testing.T) {
	f := newFixture(t)
	rotation := newRotationFixture(t, func(_ *rotationFixture, _ string, _ int) string {
		return tokenResponse(f.srv.AccessToken, "rt-1", 3600)
	})
	exit, lock := publicationShutdown(t, f, rotation)

	// The command waits for the publication instead of exiting.
	select {
	case <-exit.done:
		t.Fatalf("sandrun mcp exited with status %d before the credential store was released", exit.code)
	case <-time.After(300 * time.Millisecond):
	}
	rotation.assertStored("rt-0", "expired")

	released := time.Now()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exit.done:
	case <-time.After(mcpPublicationDrainTimeout):
		t.Fatalf("sandrun mcp did not exit within %v after the credential store was released", mcpPublicationDrainTimeout)
	}
	if exit.code != 0 {
		t.Fatalf("sandrun mcp exited with status %d", exit.code)
	}
	if elapsed := time.Since(released); elapsed > mcpPublicationDrainTimeout {
		t.Errorf("exit took %v after the release, want at most %v", elapsed, mcpPublicationDrainTimeout)
	}
	rotation.assertStored("rt-1", f.srv.AccessToken)
	rotation.assertCalls("rt-0")
}

func TestMCPShutdownKeepsNewerStoredGeneration(t *testing.T) {
	f := newFixture(t)
	rotation := newRotationFixture(t, func(_ *rotationFixture, _ string, _ int) string {
		return tokenResponse(f.srv.AccessToken, "rt-1", 3600)
	})
	exit, lock := publicationShutdown(t, f, rotation)

	// Another process of the same session stores a newer rotation. The lock is
	// advisory, so the test writes the file while it holds the lock, and the
	// publication blocked on the lock then finds a newer generation.
	newer := credstore.Credentials{
		SessionID: "session", LogtoEndpoint: rotation.url, AppID: "app", Resource: DefaultLogtoResource,
		RefreshToken: "rt-other", AccessToken: "other-access", AccessTokenExpiry: time.Now().Add(time.Hour),
	}
	b, err := json.Marshal(newer)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rotation.store.Path(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exit.done:
	case <-time.After(mcpPublicationDrainTimeout):
		t.Fatalf("sandrun mcp did not exit within %v after the credential store was released", mcpPublicationDrainTimeout)
	}
	if exit.code != 0 {
		t.Fatalf("sandrun mcp exited with status %d", exit.code)
	}
	rotation.assertStored("rt-other", "other-access")
}

func TestMCPShutdownEndsWhenCredentialStoreStaysLocked(t *testing.T) {
	old := mcpPublicationDrainTimeout
	mcpPublicationDrainTimeout = 400 * time.Millisecond
	t.Cleanup(func() { mcpPublicationDrainTimeout = old })

	f := newFixture(t)
	rotation := newRotationFixture(t, func(_ *rotationFixture, _ string, _ int) string {
		return tokenResponse(f.srv.AccessToken, "rt-1", 3600)
	})
	exit, lock := publicationShutdown(t, f, rotation)
	closed := time.Now()
	select {
	case <-exit.done:
	case <-time.After(5 * time.Second):
		t.Fatal("sandrun mcp did not exit while the credential store stayed locked")
	}
	if exit.code != 0 {
		t.Fatalf("sandrun mcp exited with status %d", exit.code)
	}
	if elapsed := time.Since(closed); elapsed < mcpPublicationDrainTimeout/2 {
		t.Errorf("exit after %v, want the wait for the publication of about %v", elapsed, mcpPublicationDrainTimeout)
	}
	rotation.assertStored("rt-0", "expired")

	// The abandoned worker still publishes after the release; wait for it so
	// that it does not write into the removed test directory.
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got, err := rotation.store.Load(); err == nil && got.RefreshToken == "rt-1" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the abandoned refresh did not publish after the release")
}
