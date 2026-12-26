// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/link"
)

type linkWrite struct {
	name string
	call func(ctx context.Context, w *world, ownsandOrg, user string) error
}

func linkWrites() []linkWrite {
	return []linkWrite{
		{name: "set", call: func(ctx context.Context, w *world, ownsandOrg, user string) error {
			_, err := w.env.User(user).OwnSandLink.SetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
				OrganizationId: w.org.ID, OwnsandOrganizationId: ownsandOrg, OwnsandApiKey: ownsandKey('a')}))
			return err
		}},
		{name: "remove", call: func(ctx context.Context, w *world, _, user string) error {
			_, err := w.env.User(user).OwnSandLink.RemoveOwnSandLink(ctx, connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{OrganizationId: w.org.ID}))
			return err
		}},
	}
}

func newLinkedWorld(t *testing.T) (*world, string) {
	t.Helper()
	w := newWorld(t)
	ownsandOrg := api.NewID()
	w.fake.AddOrg(ownsandOrg, ownsandKey('a'))
	if _, err := w.setLink(w.org.Owner, ownsandOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	return w, ownsandOrg
}

// linkState is the stored link and the count of its audit events.
type linkState struct {
	revision string
	removing bool
	audits   int
}

func readLinkState(t *testing.T, w *world) linkState {
	t.Helper()
	var s linkState
	err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT credential_revision::text, removing FROM ownsand_links WHERE organization_id = $1", w.org.ID).Scan(&s.revision, &s.removing)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = ANY($2)", w.org.ID,
		[]int16{int16(sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_SET), int16(sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_REMOVED)}).Scan(&s.audits); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestOwnSandLinkWritesRecheckCallerMembership holds an uncommitted removal or
// demotion while the RPC has already passed Authorize. The write must be
// denied without a link change, and a removal must start no cleanup.
func TestOwnSandLinkWritesRecheckCallerMembership(t *testing.T) {
	t.Parallel()
	for _, write := range linkWrites() {
		for _, tc := range []struct {
			name     string
			change   string
			wantCode connect.Code
		}{
			{name: "removed", change: "DELETE FROM memberships WHERE organization_id = $1 AND user_id = $2", wantCode: connect.CodeNotFound},
			{name: "demoted", change: "UPDATE memberships SET role = 3 WHERE organization_id = $1 AND user_id = $2", wantCode: connect.CodePermissionDenied},
		} {
			t.Run(write.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				w, ownsandOrg := newLinkedWorld(t)
				workers := newProfileWorkers(t)
				prepared := make(chan struct{}, 1)
				w.l.Links.OnRemoval(link.RemovalHook{Name: "test cleanup probe", Prepare: func(context.Context, string) error {
					prepared <- struct{}{}
					return nil
				}})
				before := readLinkState(t, w)

				holder := holdTxOutsidePool(t, w.env, tc.change, w.org.ID, w.org.Admin)
				errc := workers.start(func(ctx context.Context) error { return write.call(ctx, w, ownsandOrg, w.org.Admin) })
				waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: membershipRecheckQuery})
				holder.commit()
				wantCode(t, write.name+" after membership change", workers.result(write.name+" after the membership change commit", errc), tc.wantCode)

				if after := readLinkState(t, w); after != before {
					t.Fatalf("denied %s changed state: %+v -> %+v", write.name, before, after)
				}
				if len(prepared) != 0 {
					t.Fatalf("denied %s started the link cleanup", write.name)
				}
			})
		}
	}
}

// TestOwnSandLinkRemovalRechecksCallerAfterCleanup ends the membership while
// the cleanup runs, so only the transaction that deletes the link can see it.
func TestOwnSandLinkRemovalRechecksCallerAfterCleanup(t *testing.T) {
	t.Parallel()
	w, ownsandOrg := newLinkedWorld(t)
	w.l.Links.OnRemoval(link.RemovalHook{Name: "test revoke during cleanup", Prepare: func(ctx context.Context, orgID string) error {
		_, err := w.env.DB.Pool.Exec(ctx, "DELETE FROM memberships WHERE organization_id = $1 AND user_id = $2", orgID, w.org.Admin)
		return err
	}})
	before := readLinkState(t, w)
	wantCode(t, "remove after the membership ended during cleanup", linkWrites()[1].call(t.Context(), w, ownsandOrg, w.org.Admin), connect.CodeNotFound)
	if after := readLinkState(t, w); after != before {
		t.Fatalf("denied removal changed state: %+v -> %+v", before, after)
	}
}

// TestOwnSandLinkWritesByCredential keeps the behavior of an authorized admin
// and of a personal API key, which cannot manage integrations.
func TestOwnSandLinkWritesByCredential(t *testing.T) {
	t.Parallel()
	for _, write := range linkWrites() {
		t.Run(write.name+"/admin", func(t *testing.T) {
			t.Parallel()
			w, ownsandOrg := newLinkedWorld(t)
			before := readLinkState(t, w)
			if err := write.call(t.Context(), w, ownsandOrg, w.org.Admin); err != nil {
				t.Fatal(err)
			}
			if after := readLinkState(t, w); after.audits != before.audits+1 || after.revision == before.revision {
				t.Fatalf("authorized %s: %+v -> %+v", write.name, before, after)
			}
		})
	}
	t.Run("personal API key", func(t *testing.T) {
		t.Parallel()
		w, ownsandOrg := newLinkedWorld(t)
		_, token := w.env.NewAPIKey(w.org.ID, w.org.Admin)
		before := readLinkState(t, w)
		_, err := w.env.Bearer(token).OwnSandLink.SetOwnSandLink(t.Context(), connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
			OrganizationId: w.org.ID, OwnsandOrganizationId: ownsandOrg, OwnsandApiKey: ownsandKey('a')}))
		wantCode(t, "set with an API key", err, connect.CodePermissionDenied)
		_, err = w.env.Bearer(token).OwnSandLink.RemoveOwnSandLink(t.Context(), connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{OrganizationId: w.org.ID}))
		wantCode(t, "remove with an API key", err, connect.CodePermissionDenied)
		if after := readLinkState(t, w); after != before {
			t.Fatalf("API key changed state: %+v -> %+v", before, after)
		}
	})
}
