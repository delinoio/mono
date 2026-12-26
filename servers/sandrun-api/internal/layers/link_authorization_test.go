// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/link"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// listDevicesBarrier runs a hook inside the next ListDevices call, which is
// where SetOwnSandLink validates a key between its authorization and its
// write.
type listDevicesBarrier struct {
	ownsandclient.Factory
	hook atomic.Pointer[func(context.Context)]
}

func (b *listDevicesBarrier) New(orgID, key string) (ownsandclient.Client, error) {
	c, err := b.Factory.New(orgID, key)
	if err != nil {
		return nil, err
	}
	return &barrierClient{Client: c, barrier: b}, nil
}

type barrierClient struct {
	ownsandclient.Client
	barrier *listDevicesBarrier
}

func (c *barrierClient) ListDevices(ctx context.Context) ([]*ownsandv1.Device, error) {
	if hook := c.barrier.hook.Swap(nil); hook != nil {
		(*hook)(ctx)
	}
	return c.Client.ListDevices(ctx)
}

// membershipChange ends the admin's permission to manage integrations.
type membershipChange struct {
	name  string
	apply func(context.Context, *world) error
	code  connect.Code
}

var membershipChanges = []membershipChange{
	{name: "demotion", code: connect.CodePermissionDenied, apply: func(ctx context.Context, w *world) error {
		_, err := w.env.User(w.org.Owner).Member.UpdateMemberRole(ctx, connect.NewRequest(&sandrunv1.UpdateMemberRoleRequest{
			OrganizationId: w.org.ID, UserId: w.org.Admin, Role: sandrunv1.Role_ROLE_MEMBER}))
		return err
	}},
	{name: "removal", code: connect.CodeNotFound, apply: func(ctx context.Context, w *world) error {
		_, err := w.env.User(w.org.Owner).Member.RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{
			OrganizationId: w.org.ID, UserId: w.org.Admin}))
		return err
	}},
}

func storedLinkRow(ctx context.Context, t *testing.T, w *world) string {
	t.Helper()
	var row string
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT coalesce(string_agg(l::text, E'\\n'), '') FROM ownsand_links l WHERE organization_id = $1", w.org.ID).Scan(&row); err != nil {
		t.Fatal(err)
	}
	return row
}

// A role or membership change that commits while OwnSand validates the key
// stops the creation and the replacement of a link.
func TestSetOwnSandLinkRechecksPermissionAfterValidation(t *testing.T) {
	t.Parallel()
	for _, change := range membershipChanges {
		for _, replace := range []bool{false, true} {
			name := "create after " + change.name
			if replace {
				name = "replace after " + change.name
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				fake := ownsandfake.New()
				barrier := &listDevicesBarrier{Factory: fake}
				w := &world{fake: fake, l: &layers.Layers{}}
				w.env = testenv.New(t, testenv.WithLayerOptions(layers.Options{OwnSand: barrier}, w.l))
				// Only the RPC under test may call ListDevices.
				w.env.StopBackground()
				w.org = w.env.NewOrg("alice")
				osOrg := api.NewID()
				fake.AddOrg(osOrg, ownsandKey('a'))
				if replace {
					if _, err := w.setLink(w.org.Admin, osOrg, ownsandKey('a')); err != nil {
						t.Fatal(err)
					}
					fake.AddOrg(osOrg, ownsandKey('b'))
				}
				before := storedLinkRow(ctx, t, w)
				audits := countAudit(t, w.env, w.org.ID, sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_SET)
				var changed atomic.Bool
				hook := func(context.Context) {
					if err := change.apply(ctx, w); err != nil {
						t.Errorf("%s: %v", change.name, err)
						return
					}
					changed.Store(true)
				}
				barrier.hook.Store(&hook)
				key := ownsandKey('a')
				if replace {
					key = ownsandKey('b')
				}

				_, err := w.setLink(w.org.Admin, osOrg, key)

				wantCode(t, "SetOwnSandLink", err, change.code)
				if !changed.Load() {
					t.Fatal("the membership change did not run during validation")
				}
				if after := storedLinkRow(ctx, t, w); after != before {
					t.Fatalf("stored link rows changed from %q to %q", before, after)
				}
				if got := countAudit(t, w.env, w.org.ID, sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_SET); got != audits {
					t.Fatalf("link set audit events = %d, want %d", got, audits)
				}
			})
		}
	}
}

// A role or membership change that commits during the unlink preparation keeps
// the link, its key and its queued work.
func TestRemoveOwnSandLinkRechecksPermissionAfterPreparation(t *testing.T) {
	t.Parallel()
	for _, change := range membershipChanges {
		t.Run(change.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			w := newWorkWorld(t, devsession.Timing{})
			profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
			// Without the engine, the dev session stays queued.
			w.env.StopBackground()
			requestID := w.createSession(t, w.env.User(w.org.Member), profileID).GetDevSessionId()
			before := storedLinkRow(ctx, t, w.world)
			var changed, deletedKey atomic.Bool
			// The hook runs after the hook of the work layer, which deletes the
			// runners.
			w.l.Links.OnRemoval(link.RemovalHook{
				Name: "test-revoke",
				Prepare: func(context.Context, string) error {
					if err := change.apply(ctx, w.world); err != nil {
						return err
					}
					changed.Store(true)
					return nil
				},
				InTx: func(context.Context, pgx.Tx, string) (func(context.Context), error) {
					deletedKey.Store(true)
					return nil, nil
				},
			})

			_, err := w.env.User(w.org.Admin).OwnSandLink.RemoveOwnSandLink(ctx, connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{OrganizationId: w.org.ID}))

			wantCode(t, "RemoveOwnSandLink", err, change.code)
			if !changed.Load() {
				t.Fatal("the membership change did not run during preparation")
			}
			if deletedKey.Load() {
				t.Fatal("the deletion hooks ran for a denied unlink")
			}
			lk, ok, err := w.l.Links.Get(ctx, w.env.DB.Pool, w.org.ID)
			if err != nil || !ok || lk.Removing || !lk.Dispatchable() {
				t.Fatalf("link after denied unlink: %+v %v %v", lk, ok, err)
			}
			if after := storedLinkRow(ctx, t, w.world); after != before {
				t.Fatalf("stored link row changed from %q to %q", before, after)
			}
			if req := workRequest(t, w, requestID); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
				t.Fatalf("queued request after denied unlink: %v", req)
			}
			if got := countAudit(t, w.env, w.org.ID, sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_REMOVED); got != 0 {
				t.Fatalf("link removal audit events = %d, want 0", got)
			}
		})
	}
}

// A role or membership change that commits after admission and before the
// cleanup stops the unlink before it deletes anything.
func TestRemoveOwnSandLinkRechecksPermissionBeforeCleanup(t *testing.T) {
	t.Parallel()
	for _, change := range membershipChanges {
		t.Run(change.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			w := newWorkWorld(t, devsession.Timing{})
			profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
			sessionID := w.createSession(t, w.env.User(w.org.Member), profileID).GetDevSessionId()
			w.waitState(t, sessionID, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
			var prepared atomic.Bool
			w.l.Links.OnRemoval(link.RemovalHook{
				Name: "test-observe",
				Prepare: func(context.Context, string) error {
					prepared.Store(true)
					return nil
				},
			})
			// The held link row parks the unlink at its claim, after admission.
			held := holdTxOutsidePool(t, w.env, "SELECT 1 FROM ownsand_links WHERE organization_id = $1 FOR UPDATE", w.org.ID)
			removed := make(chan error, 1)
			go func() {
				_, err := w.env.User(w.org.Admin).OwnSandLink.RemoveOwnSandLink(ctx, connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{OrganizationId: w.org.ID}))
				removed <- err
			}()
			waitForLockWaiterOrError(t, w.env, lockWait{blockerPID: held.pid, query: "FROM ownsand_links WHERE organization_id = $1 FOR UPDATE"}, removed)
			if err := change.apply(ctx, w.world); err != nil {
				t.Fatal(err)
			}
			held.commit()

			wantCode(t, "RemoveOwnSandLink", <-removed, change.code)
			if prepared.Load() {
				t.Fatal("cleanup ran for a revoked caller")
			}
			if session := w.session(t, sessionID); session.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING {
				t.Fatalf("dev session after denied unlink: %v", session)
			}
			if sandboxes := w.fake.Sandboxes(w.osOrg); len(sandboxes) != 1 || sandboxes[0].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
				t.Fatalf("sandboxes after denied unlink: %v", sandboxes)
			}
			lk, ok, err := w.l.Links.Get(ctx, w.env.DB.Pool, w.org.ID)
			if err != nil || !ok || lk.Removing || !lk.Dispatchable() {
				t.Fatalf("link after denied unlink: %+v %v %v", lk, ok, err)
			}
		})
	}
}
