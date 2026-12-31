// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// callerEnd is how the caller of a transfer tool ends, if it does.
type callerEnd int

const (
	// callerStaysDuringWait keeps the caller active while the wait ends.
	callerStaysDuringWait callerEnd = iota
	// callerStaysDuringTransfer keeps the caller active while the transfer
	// completes.
	callerStaysDuringTransfer
	// callerCancels cancels the caller while the transfer is held.
	callerCancels
	// callerDeadlinePassesBeforeTransfer passes the caller deadline before
	// the transfer completes.
	callerDeadlinePassesBeforeTransfer
	// callerDeadlinePassesBeforeWait passes the caller deadline before the
	// wait returns a running snapshot.
	callerDeadlinePassesBeforeWait
)

// TestTransferToolsCallerEndAfterHandoff checks that sync and download, which
// hand off the tool deadline, still report a caller that ended before the
// handler completed, while the started transfer continues and stays pollable.
func TestTransferToolsCallerEndAfterHandoff(t *testing.T) { //nolint:paralleltest // Not parallel: newTransferRepo changes the process environment.
	for _, tool := range []string{"sync", "download"} {
		for _, tc := range []struct {
			name    string
			end     callerEnd
			wantErr string
		}{
			{name: "active caller, wait ends", end: callerStaysDuringWait},
			{name: "active caller, transfer completes", end: callerStaysDuringTransfer},
			{name: "canceled", end: callerCancels, wantErr: "canceled:"},
			{name: "deadline before the transfer completes", end: callerDeadlinePassesBeforeTransfer, wantErr: "deadline_exceeded:"},
			{name: "deadline before the wait ends", end: callerDeadlinePassesBeforeWait, wantErr: "deadline_exceeded:"},
		} {
			t.Run(tool+"/"+tc.name, func(t *testing.T) {
				repo := newTransferRepo(t)
				if err := os.WriteFile(filepath.Join(repo, "main.c"), []byte("int main(){}"), 0o644); err != nil {
					t.Fatal(err)
				}
				gate := sandrunv1connect.DevSessionServiceWriteDevSessionFileProcedure
				if tool == "download" {
					gate = sandrunv1connect.DevSessionServiceGetDevSessionProcedure
				}
				var afterWait atomic.Pointer[func()]
				f := newShutdownFixture(t, Config{WorkDir: repo, afterTransferWait: func() {
					if hook := afterWait.Load(); hook != nil {
						(*hook)()
					}
				}}, gate)
				id := f.session()
				if err := os.WriteFile(filepath.Join(f.ws, "out.txt"), []byte("out"), 0o644); err != nil {
					t.Fatal(err)
				}

				// The reported deadline never delivers its error, so only the
				// handler's own check can apply it.
				var deadline atomic.Pointer[time.Time]
				initial := time.Now().Add(MaxWait / 2)
				deadline.Store(&initial)
				passDeadline := func() {
					passed := time.Now()
					deadline.Store(&passed)
				}
				cancelable, cancel := context.WithCancel(t.Context())
				defer cancel()
				ctx := movableDeadlineContext{Context: cancelable, deadline: &deadline}

				var wait *int
				switch tc.end {
				case callerStaysDuringWait:
					wait = new(0)
				case callerDeadlinePassesBeforeWait:
					wait = new(0)
					afterWait.Store(&passDeadline)
				case callerStaysDuringTransfer, callerCancels, callerDeadlinePassesBeforeTransfer:
				}

				type outcome struct {
					result transferResult
					err    error
				}
				called := make(chan outcome, 1)
				go func() {
					var o outcome
					switch tool {
					case "sync":
						_, o.result, o.err = withToolDeadline(MaxWait, f.server.sync)(ctx, nil, syncArgs{SessionID: id, WaitSeconds: wait})
					case "download":
						_, o.result, o.err = withToolDeadline(MaxWait, f.server.download)(ctx, nil, downloadArgs{
							SessionID: id, GuestPath: "out.txt", LocalPath: filepath.Join(t.TempDir(), "out.txt"), WaitSeconds: wait,
						})
					}
					called <- o
				}()
				select {
				case <-f.arrived:
				case <-time.After(5 * time.Second):
					t.Fatal("the transfer did not reach the gated request")
				}
				switch tc.end {
				case callerCancels:
					cancel()
				case callerDeadlinePassesBeforeTransfer:
					passDeadline()
					f.release()
				case callerStaysDuringTransfer:
					f.release()
				case callerStaysDuringWait, callerDeadlinePassesBeforeWait:
				}
				var got outcome
				select {
				case got = <-called:
				case <-time.After(10 * time.Second):
					t.Fatalf("%s did not return", tool)
				}
				afterWait.Store(nil)

				switch {
				case tc.wantErr != "":
					if got.err == nil || !strings.HasPrefix(got.err.Error(), tc.wantErr) || got.result.TransferID != "" {
						t.Fatalf("%s = %+v, %v; want %s", tool, got.result, got.err, tc.wantErr)
					}
				case got.err != nil || got.result.TransferID == "" || got.result.Running != (tc.end == callerStaysDuringWait):
					t.Fatalf("%s = %+v, %v; want a result", tool, got.result, got.err)
				}

				f.server.mu.Lock()
				var transferID string
				for tid := range f.server.transfers {
					transferID = tid
				}
				f.server.mu.Unlock()
				if transferID == "" {
					t.Fatal("the transfer is not in the registry")
				}
				f.release()
				_, final, err := f.server.transferStatus(t.Context(), nil, transferStatusArgs{TransferID: transferID})
				if err != nil || final.Running || (final.Sync == nil && final.Download == nil) {
					t.Fatalf("transfer_status after release = %+v, %v; want a completed transfer", final, err)
				}
			})
		}
	}
}
