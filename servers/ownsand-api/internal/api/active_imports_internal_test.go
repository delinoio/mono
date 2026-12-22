// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"log/slog"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

// TestActiveImportsAssignmentBoundToWaitContext checks that an assignment
// stops authorizing when its wait context ends, before the waiter releases it,
// and that another live assignment of the same channel keeps authorizing.
func TestActiveImportsAssignmentBoundToWaitContext(t *testing.T) {
	t.Parallel()
	conn := hub.New().Register(t.Context(), "device", "org")
	var imports activeImports

	waitCtx, expire := context.WithCancel(t.Context())
	release := imports.register(waitCtx, conn, "snapshot", "command-1")
	if !imports.assigned(conn, "snapshot") {
		t.Fatal("a live assignment was not reported")
	}
	liveCtx, cancelLive := context.WithCancel(t.Context())
	defer cancelLive()
	imports.register(liveCtx, conn, "snapshot", "command-2")

	expire()
	// The expired assignment is still recorded (its waiter did not release
	// it), but the live one of the same snapshot still counts.
	if !imports.assigned(conn, "snapshot") {
		t.Fatal("the live assignment stopped counting with the expired one")
	}
	cancelLive()
	if imports.assigned(conn, "snapshot") {
		t.Fatal("expired assignments authorize signing")
	}
	release()
	release() // idempotent
}

// TestActiveImportsEndIsScopedAndIdempotent checks that ending one command
// leaves the other assignments of the channel, and the same command on
// another channel, in place.
func TestActiveImportsEndIsScopedAndIdempotent(t *testing.T) {
	t.Parallel()
	h := hub.New()
	conn := h.Register(t.Context(), "device", "org")
	other := h.Register(t.Context(), "other-device", "org")
	var imports activeImports
	imports.register(t.Context(), conn, "snapshot", "command-1")
	imports.register(t.Context(), conn, "snapshot", "command-2")
	imports.register(t.Context(), other, "snapshot", "command-1")

	imports.end(conn, "snapshot", "command-1")
	imports.end(conn, "snapshot", "command-1")
	if !imports.assigned(conn, "snapshot") {
		t.Fatal("ending command-1 removed command-2")
	}
	if !imports.assigned(other, "snapshot") {
		t.Fatal("ending a command of one channel removed another channel")
	}
	imports.end(conn, "snapshot", "command-2")
	if imports.assigned(conn, "snapshot") {
		t.Fatal("the channel stayed assigned after both commands ended")
	}
}

// TestHandleCommandResultEndsImportAssignment checks that the server ends an
// import assignment when it accepts the terminal result of the import
// command, before it applies the result or hands it to the waiter, so the
// window until the waiter releases the assignment authorizes no URL. A result
// of another command, or from another channel's command, leaves it in place.
func TestHandleCommandResultEndsImportAssignment(t *testing.T) {
	t.Parallel()
	h := hub.New()
	conn := h.Register(t.Context(), "device", "org")
	s := &Service{Hub: h, Logger: slog.New(slog.DiscardHandler)}
	now := time.Now()
	s.imports.register(t.Context(), conn, "snapshot", "import-1")
	s.imports.register(t.Context(), conn, "snapshot", "import-2")
	s.commands.add("import-1", commandInfo{kind: cmdImportSnapshot, deviceID: "device", generation: conn.Generation, snapshotID: "snapshot"}, conn, now)
	s.commands.add("import-2", commandInfo{kind: cmdImportSnapshot, deviceID: "device", generation: conn.Generation, snapshotID: "snapshot"}, conn, now)

	// The agent rejected the import: a terminal result without a database
	// effect on the assignment.
	s.handleCommandResult(t.Context(), conn, &ownsandv1.AgentCommandResult{
		CommandId: "import-1", Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_UNIMPLEMENTED, Message: "rejected by the test"},
	})
	if !s.imports.assigned(conn, "snapshot") {
		t.Fatal("the result of import-1 ended import-2")
	}
	s.handleCommandResult(t.Context(), conn, &ownsandv1.AgentCommandResult{
		CommandId: "import-2", Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_UNIMPLEMENTED, Message: "rejected by the test"},
	})
	if s.imports.assigned(conn, "snapshot") {
		t.Fatal("the assignment outlived the accepted result")
	}
}

// TestActiveImportsRunningCoversLiveAssignmentsOnly checks that a snapshot has
// a running import only while an assignment of it has a live wait context on
// an open channel.
func TestActiveImportsRunningCoversLiveAssignmentsOnly(t *testing.T) {
	t.Parallel()
	h := hub.New()
	channelCtx, closeChannel := context.WithCancel(t.Context())
	defer closeChannel()
	conn := h.Register(channelCtx, "device", "org")
	var imports activeImports

	waitCtx, expire := context.WithCancel(t.Context())
	release := imports.register(waitCtx, conn, "snapshot", "command-1")
	if !imports.running("snapshot") || imports.running("other-snapshot") {
		t.Fatal("running does not follow the assigned snapshot")
	}
	expire()
	if imports.running("snapshot") {
		t.Fatal("an expired assignment counts as running")
	}
	release()

	release = imports.register(t.Context(), conn, "snapshot", "command-2")
	defer release()
	closeChannel()
	if imports.running("snapshot") {
		t.Fatal("an assignment of a closed channel counts as running")
	}
}
