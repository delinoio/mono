// SPDX-License-Identifier: FSL-1.1-ALv2

package link_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

const unlinkCommitMarker = "ownsand-unlink-commit-fault"

// uncertainRemovalFixture links one organization, caches its OwnSand client
// and marks the final unlink transaction for a commit fault.
type uncertainRemovalFixture struct {
	t     *testing.T
	ctx   context.Context
	env   *testenv.Env
	wired layers.Layers
	fake  *ownsandfake.Fake
	fault *dbtest.CommitFault
	org   testenv.Org
	osOrg string
}

func newUncertainRemovalFixture(t *testing.T) *uncertainRemovalFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	f := &uncertainRemovalFixture{t: t, ctx: ctx, fake: ownsandfake.New(), fault: dbtest.NewCommitFault(unlinkCommitMarker)}
	f.env = testenv.New(t, testenv.WithCommitFault(t, f.fault), testenv.WithLayers(f.fake, &f.wired))
	// The notice marks the transaction that deletes the link for the fault.
	for _, stmt := range []string{
		`CREATE FUNCTION announce_link_delete() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE NOTICE '` + unlinkCommitMarker + `'; RETURN OLD; END $$`,
		`CREATE TRIGGER announce_link_delete AFTER DELETE ON ownsand_links FOR EACH ROW EXECUTE FUNCTION announce_link_delete()`,
	} {
		if _, err := f.env.DB.Pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	f.org, f.osOrg = f.env.NewOrg("uncertain"), api.NewID()
	f.link()
	return f
}

// link sets the link and caches its client.
func (f *uncertainRemovalFixture) link() {
	f.t.Helper()
	key := "osk_" + strings.Repeat("u", 43)
	f.fake.AddOrg(f.osOrg, key)
	if _, err := f.env.User(f.org.Admin).OwnSandLink.SetOwnSandLink(f.ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
		OrganizationId: f.org.ID, OwnsandOrganizationId: f.osOrg, OwnsandApiKey: key,
	})); err != nil {
		f.t.Fatal(err)
	}
	if _, _, err := f.wired.Links.Client(f.ctx, f.org.ID); err != nil {
		f.t.Fatal(err)
	}
	if _, ok := f.wired.Links.CachedRevisionForTest(f.org.ID); !ok {
		f.t.Fatal("the client was not cached after the lookup")
	}
}

func (f *uncertainRemovalFixture) unlink() error {
	_, err := f.env.User(f.org.Admin).OwnSandLink.RemoveOwnSandLink(f.ctx, connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{OrganizationId: f.org.ID}))
	return err
}

func (f *uncertainRemovalFixture) linkRows() int {
	f.t.Helper()
	var n int
	if err := f.env.DB.Pool.QueryRow(f.ctx, "SELECT count(*) FROM ownsand_links WHERE organization_id = $1", f.org.ID).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// The final unlink COMMIT reaches PostgreSQL but its reply is lost. The RPC
// fails, the link is durably gone and the cached client must not survive.
func TestUnlinkEvictsOwnSandClientAfterLostCommitReply(t *testing.T) {
	f := newUncertainRemovalFixture(t)
	f.fault.Arm(dbtest.CommitFaultLoseReply)
	if err := f.unlink(); err == nil {
		t.Fatal("unlink with a lost COMMIT reply succeeded, want an error")
	}
	if got := f.fault.Fired(); got != 1 {
		t.Fatalf("COMMIT faults fired = %d, want 1", got)
	}
	if n := f.linkRows(); n != 0 {
		t.Fatalf("link rows after the committed unlink = %d, want 0", n)
	}
	if _, ok := f.wired.Links.CachedRevisionForTest(f.org.ID); ok {
		t.Fatal("the unlinked organization's OwnSand client is still cached")
	}
}

// Control: the connection drops before the COMMIT, PostgreSQL rolls the
// unlink back and the link keeps its cached client.
func TestUnlinkKeepsOwnSandClientAfterRollback(t *testing.T) {
	f := newUncertainRemovalFixture(t)
	before, _ := f.wired.Links.CachedRevisionForTest(f.org.ID)
	f.fault.Arm(dbtest.CommitFaultDropBeforeCommit)
	if err := f.unlink(); err == nil {
		t.Fatal("unlink with a dropped COMMIT succeeded, want an error")
	}
	if got := f.fault.Fired(); got != 1 {
		t.Fatalf("COMMIT faults fired = %d, want 1", got)
	}
	if n := f.linkRows(); n != 1 {
		t.Fatalf("link rows after the rolled-back unlink = %d, want 1", n)
	}
	if after, ok := f.wired.Links.CachedRevisionForTest(f.org.ID); !ok || after != before {
		t.Fatalf("cached revision after rollback = %q (cached %v), want %q kept", after, ok, before)
	}
}

// A durable removal that left its client cached is repaired by the next
// lookup, which finds no link row.
func TestClientLookupEvictsOwnSandClientOfRemovedLink(t *testing.T) {
	f := newUncertainRemovalFixture(t)
	// Setting the link kicks a dispatcher pass for the organization. That
	// pass reads the link row and then calls Links.Client, so a pass that
	// reads the row before the DELETE below calls Client after it, finds no
	// row and evicts the client by itself (which the dispatcher is meant to
	// do). Under load the kicked pass can run late enough to do this between
	// the DELETE and the cache check. Stop the background loops first, so the
	// lookup below is the only caller that can evict.
	f.env.StopBackground()
	if _, err := f.env.DB.Pool.Exec(f.ctx, "DELETE FROM ownsand_links WHERE organization_id = $1", f.org.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.wired.Links.CachedRevisionForTest(f.org.ID); !ok {
		t.Fatal("the fixture should still cache the client")
	}
	if _, _, err := f.wired.Links.Client(f.ctx, f.org.ID); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("lookup without a link: %v, want failed_precondition", err)
	}
	if _, ok := f.wired.Links.CachedRevisionForTest(f.org.ID); ok {
		t.Fatal("the lookup left the removed link's client cached")
	}
}

// An eviction that observed an older client must keep the client of a newer
// credential revision.
func TestEvictionKeepsOwnSandClientOfNewerRevision(t *testing.T) {
	f := newUncertainRemovalFixture(t)
	stale, _ := f.wired.Links.CachedRevisionForTest(f.org.ID)
	// Set a replacement key: the revision changes and the client is rebuilt.
	f.link()
	newer, ok := f.wired.Links.CachedRevisionForTest(f.org.ID)
	if !ok || newer == stale {
		t.Fatalf("replacement revision = %q (cached %v), want a revision other than %q", newer, ok, stale)
	}
	f.wired.Links.EvictObservedForTest(f.org.ID, stale)
	if got, ok := f.wired.Links.CachedRevisionForTest(f.org.ID); !ok || got != newer {
		t.Fatalf("cached revision after the stale eviction = %q (cached %v), want %q kept", got, ok, newer)
	}
	f.wired.Links.EvictObservedForTest(f.org.ID, newer)
	if _, ok := f.wired.Links.CachedRevisionForTest(f.org.ID); ok {
		t.Fatal("the eviction of the observed revision kept the client")
	}
}

// The deletion COMMIT reply is lost and no later session can confirm the
// outcome, so the core runs neither AfterCommit nor Abort. The link layer
// reconciles with the link row and evicts the client of the deleted
// organization.
func TestOrganizationDeletionEvictsOwnSandClientWhenOutcomeUnconfirmed(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	fake := ownsandfake.New()
	fault := &testenv.SessionCommitFault{AfterStatement: "DELETE FROM organizations WHERE organization_id", FailLaterSessions: true}
	var wired layers.Layers
	env := testenv.New(t, testenv.WithSessionCommitFault(t, fault), testenv.WithLayers(fake, &wired))
	org, osOrg := env.NewOrg("unconfirmed"), api.NewID()
	key := "osk_" + strings.Repeat("c", 43)
	fake.AddOrg(osOrg, key)
	if _, err := env.User(org.Admin).OwnSandLink.SetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
		OrganizationId: org.ID, OwnsandOrganizationId: osOrg, OwnsandApiKey: key,
	})); err != nil {
		t.Fatal(err)
	}
	if _, _, err := wired.Links.Client(ctx, org.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.User(org.Owner).Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID})); err == nil {
		t.Fatal("deletion with an unconfirmed outcome succeeded, want an error")
	}
	if n := fault.Acknowledged.Load(); n != 1 {
		t.Fatalf("dropped COMMIT responses = %d, want 1", n)
	}
	var orgs int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM organizations WHERE organization_id = $1", org.ID).Scan(&orgs); err != nil || orgs != 0 {
		t.Fatalf("organization rows after the committed deletion = %d (%v), want 0", orgs, err)
	}
	if _, ok := wired.Links.CachedRevisionForTest(org.ID); ok {
		t.Fatal("the deleted organization's OwnSand client is still cached")
	}
}
