// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

// deleteSandboxClient answers DeleteSandbox with del and fails every other call.
type deleteSandboxClient struct {
	ownsandclient.Client
	del func(ctx context.Context) (*ownsandv1.Sandbox, error)
}

func (c deleteSandboxClient) DeleteSandbox(ctx context.Context, _ string) (*ownsandv1.Sandbox, error) {
	return c.del(ctx)
}

// TestRemoveSandboxUnauthenticatedProvenance verifies that the Connect
// client's report of an intermediary's plain HTTP 401 as unauthenticated says
// nothing about the OwnSand key: the deletion stays pending for a retry and
// the idle_ttl fallback does not run. The wire unauthenticated control needs
// the link table and runs in the layers tests.
func TestRemoveSandboxUnauthenticatedProvenance(t *testing.T) { //nolint:paralleltest // Not parallel: newClosedPool sets process environment variables with t.Setenv.
	// New needs a pool; removeSandbox with a stored sandbox ID never uses it.
	pool := newClosedPool(t)
	deleted := &ownsandv1.Sandbox{SandboxId: "sandbox", State: ownsandv1.SandboxState_SANDBOX_STATE_DELETED}
	for _, tc := range []struct {
		name     string
		err      error
		wantDone bool
	}{
		{name: "success", wantDone: true},
		{name: "wire not found", err: connect.NewWireError(connect.CodeNotFound, errors.New("sandbox not found")), wantDone: true},
		{name: "intermediary not found", err: connect.NewError(connect.CodeNotFound, errors.New("404 from a gateway"))},
		{name: "intermediary unauthenticated", err: connect.NewError(connect.CodeUnauthenticated, errors.New("proxy authentication required"))},
		{name: "wire unavailable", err: connect.NewWireError(connect.CodeUnavailable, errors.New("device busy"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			e := New(&api.Service{DB: &db.DB{Pool: pool}, Logger: slog.New(slog.NewTextHandler(&logs, nil))}, nil, nil, nil, Timing{})
			client := deleteSandboxClient{del: func(context.Context) (*ownsandv1.Sandbox, error) {
				if tc.err != nil {
					return nil, tc.err
				}
				return deleted, nil
			}}
			done := e.removeSandbox(t.Context(), client, "1", &Runner{ID: "runner", SandboxID: "sandbox"})
			if done != tc.wantDone {
				t.Fatalf("removeSandbox = %t, want %t\n%s", done, tc.wantDone, logs.String())
			}
			if strings.Contains(logs.String(), "runner_sandbox_delete_skipped") {
				t.Fatalf("idle_ttl fallback logged\n%s", logs.String())
			}
		})
	}
}
