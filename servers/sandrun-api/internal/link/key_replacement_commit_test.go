// SPDX-License-Identifier: FSL-1.1-ALv2

package link_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

const replacementCommitMarker = "ownsand-key-replacement-commit-fault"

// heldFactory builds clients of the fake. While it holds a key, the build of a
// client for that key blocks until release, after the lookup has read the link
// row and before it can cache its client.
type heldFactory struct {
	fake    *ownsandfake.Fake
	held    atomic.Pointer[string]
	entered chan struct{}
	release chan struct{}
}

func (f *heldFactory) New(ownsandOrganizationID, apiKey string) (ownsandclient.Client, error) {
	if held := f.held.Load(); held != nil && *held == apiKey && f.held.CompareAndSwap(held, nil) {
		close(f.entered)
		<-f.release
	}
	return f.fake.New(ownsandOrganizationID, apiKey)
}

// keyReplacementFixture links one organization and marks every update of its
// link row for a commit fault.
type keyReplacementFixture struct {
	t       *testing.T
	ctx     context.Context
	env     *testenv.Env
	wired   layers.Layers
	factory *heldFactory
	fault   *dbfixture.CommitFault
	org     testenv.Org
	osOrg   string
	oldKey  string
}

func newKeyReplacementFixture(t *testing.T) *keyReplacementFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	fake := ownsandfake.New()
	f := &keyReplacementFixture{t: t, ctx: ctx, fault: dbfixture.NewCommitFault(replacementCommitMarker),
		factory: &heldFactory{fake: fake, entered: make(chan struct{}), release: make(chan struct{})}}
	f.env = testenv.New(t, testenv.WithCommitFault(t, f.fault),
		testenv.WithLayerOptions(layers.Options{OwnSand: f.factory}, &f.wired))
	// A background lookup could cache the new revision before the test reads
	// the cache that the replacement left.
	f.env.StopBackground()
	f.exec(`CREATE FUNCTION announce_link_update() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE NOTICE '` + replacementCommitMarker + `'; RETURN NEW; END $$`)
	f.exec(`CREATE TRIGGER announce_link_update AFTER UPDATE ON ownsand_links FOR EACH ROW EXECUTE FUNCTION announce_link_update()`)
	f.org, f.osOrg, f.oldKey = f.env.NewOrg("replacement"), api.NewID(), "osk_"+strings.Repeat("o", 43)
	fake.AddOrg(f.osOrg, f.oldKey)
	if err := f.set(f.oldKey, nil); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *keyReplacementFixture) exec(stmt string) {
	f.t.Helper()
	if _, err := f.env.DB.Pool.Exec(f.ctx, stmt); err != nil {
		f.t.Fatal(err)
	}
}

func (f *keyReplacementFixture) set(key string, expectedID *string) error {
	_, err := f.env.User(f.org.Admin).OwnSandLink.SetOwnSandLink(f.ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
		OrganizationId: f.org.ID, OwnsandOrganizationId: f.osOrg, OwnsandApiKey: key, ExpectedOwnsandLinkId: expectedID,
	}))
	return err
}

// replace sets a new key that the fake accepts.
func (f *keyReplacementFixture) replace(expectedID *string) error {
	key := "osk_" + strings.Repeat("n", 43)
	f.factory.fake.AddOrg(f.osOrg, key)
	return f.set(key, expectedID)
}

// warm caches the client of the current revision.
func (f *keyReplacementFixture) warm() (ownsandclient.Client, string) {
	f.t.Helper()
	client, _, err := f.wired.Links.Client(f.ctx, f.org.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	revision, ok := f.wired.Links.CachedRevisionForTest(f.org.ID)
	if !ok {
		f.t.Fatal("the client was not cached after the lookup")
	}
	return client, revision
}

func (f *keyReplacementFixture) storedRevision() (linkID, revision string) {
	f.t.Helper()
	if err := f.env.DB.Pool.QueryRow(f.ctx, "SELECT ownsand_link_id::text, credential_revision::text FROM ownsand_links WHERE organization_id = $1", f.org.ID).Scan(&linkID, &revision); err != nil {
		f.t.Fatal(err)
	}
	return linkID, revision
}

func (f *keyReplacementFixture) assertNotCached() {
	f.t.Helper()
	if revision, ok := f.wired.Links.CachedRevisionForTest(f.org.ID); ok {
		f.t.Fatalf("the client of revision %q is still cached", revision)
	}
}

// The replacement COMMIT reaches PostgreSQL but its reply is lost. The RPC
// fails, the new key is durable and the previous client must not survive.
func TestKeyReplacementEvictsOwnSandClientAfterLostCommitReply(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		expected bool
	}{{name: "replace"}, {name: "replace with expected link ID", expected: true}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newKeyReplacementFixture(t)
			_, old := f.warm()
			linkID, _ := f.storedRevision()
			var expectedID *string
			if tc.expected {
				expectedID = &linkID
			}
			f.fault.Arm(dbfixture.CommitFaultLoseReply)
			if err := f.replace(expectedID); err == nil {
				t.Fatal("replacement with a lost COMMIT reply succeeded, want an error")
			}
			if got := f.fault.Fired(); got != 1 {
				t.Fatalf("COMMIT faults fired = %d, want 1", got)
			}
			if _, stored := f.storedRevision(); stored == old {
				t.Fatal("the replacement did not commit")
			}
			f.assertNotCached()
		})
	}
}

// A lookup that read the previous revision before the commit must not put its
// client into the cache after the replacement evicted it.
func TestKeyReplacementStopsInFlightLookupAfterLostCommitReply(t *testing.T) {
	t.Parallel()
	f := newKeyReplacementFixture(t)
	release := func() { close(f.factory.release) }
	defer func() {
		if release != nil {
			release()
		}
	}()
	f.factory.held.Store(&f.oldKey)
	done := make(chan error, 1)
	go func() {
		_, _, err := f.wired.Links.Client(f.ctx, f.org.ID)
		done <- err
	}()
	select {
	case <-f.factory.entered:
	case <-f.ctx.Done():
		t.Fatal("the lookup did not build a client for the previous key")
	}

	f.fault.Arm(dbfixture.CommitFaultLoseReply)
	if err := f.replace(nil); err == nil {
		t.Fatal("replacement with a lost COMMIT reply succeeded, want an error")
	}
	if got := f.fault.Fired(); got != 1 {
		t.Fatalf("COMMIT faults fired = %d, want 1", got)
	}
	release()
	release = nil
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	f.assertNotCached()
}

// PostgreSQL is still running the COMMIT when the settlement wait ends, so the
// outcome stays unknown. The instance cannot keep the previous client, because
// the replacement can still commit.
func TestKeyReplacementEvictsOwnSandClientWhenCommitOutcomeUnknown(t *testing.T) {
	t.Parallel()
	f := newKeyReplacementFixture(t)
	f.warm()
	const gate = "hashtext('ownsand-key-replacement-gate')"
	f.exec(`CREATE FUNCTION hold_link_update() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_advisory_xact_lock(` + gate + `); RETURN NULL; END $$`)
	f.exec(`CREATE CONSTRAINT TRIGGER hold_link_update AFTER UPDATE ON ownsand_links DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION hold_link_update()`)
	holder, err := f.env.DB.Pool.Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release()
	if _, err := holder.Exec(f.ctx, "SELECT pg_advisory_lock("+gate+")"); err != nil {
		t.Fatal(err)
	}
	unlock := func() {
		if _, err := holder.Exec(context.WithoutCancel(f.ctx), "SELECT pg_advisory_unlock_all()"); err != nil {
			t.Error(err)
		}
	}
	defer unlock()

	f.fault.Arm(dbfixture.CommitFaultDropAfterSend)
	if err := f.replace(nil); err == nil {
		t.Fatal("replacement with an unknown COMMIT outcome succeeded, want an error")
	}
	if got := f.fault.Fired(); got != 1 {
		t.Fatalf("COMMIT faults fired = %d, want 1", got)
	}
	if !strings.Contains(f.env.Logs.String(), "commit_outcome_unknown") {
		t.Fatal("the settlement did not report an unknown outcome")
	}
	f.assertNotCached()
}

// Controls: an acknowledged replacement evicts the previous client, and a
// rolled-back replacement keeps the client of the still current revision.
func TestKeyReplacementCacheAfterAcknowledgedAndRolledBackCommit(t *testing.T) {
	t.Parallel()
	t.Run("acknowledged", func(t *testing.T) {
		f := newKeyReplacementFixture(t)
		f.warm()
		if err := f.replace(nil); err != nil {
			t.Fatal(err)
		}
		f.assertNotCached()
	})
	t.Run("rolled back", func(t *testing.T) {
		f := newKeyReplacementFixture(t)
		client, old := f.warm()
		f.fault.Arm(dbfixture.CommitFaultDropBeforeCommit)
		if err := f.replace(nil); err == nil {
			t.Fatal("replacement with a dropped COMMIT succeeded, want an error")
		}
		if got := f.fault.Fired(); got != 1 {
			t.Fatalf("COMMIT faults fired = %d, want 1", got)
		}
		if _, stored := f.storedRevision(); stored != old {
			t.Fatalf("stored revision after rollback = %q, want %q", stored, old)
		}
		if got := f.wired.Links.CachedClientForTest(f.org.ID); got != client {
			t.Fatal("the rolled-back replacement dropped the cached client of the current revision")
		}
	})
}
