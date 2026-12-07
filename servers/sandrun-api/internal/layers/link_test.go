// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/ratelimit"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/link"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestOwnSandLink(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	osOrg, otherOS := api.NewID(), api.NewID()
	w.fake.AddOrg(osOrg, ownsandKey('a'))
	w.fake.AddOrg(otherOS, ownsandKey('b'))

	got, err := w.env.User(w.org.Member).OwnSandLink.GetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{OrganizationId: w.org.ID}))
	if err != nil || got.Msg.GetLink() != nil {
		t.Fatalf("no link yet: %v %v", got, err)
	}
	_, err = w.setLink(w.org.Member, osOrg, ownsandKey('a'))
	wantCode(t, "member sets", err, connect.CodePermissionDenied)
	_, err = w.setLink(w.org.Admin, osOrg, "not-a-key")
	wantCode(t, "malformed key", err, connect.CodeInvalidArgument)
	_, err = w.setLink(w.org.Admin, osOrg, ownsandKey('z'))
	wantCode(t, "unknown key", err, connect.CodeInvalidArgument)
	_, err = w.setLink(w.org.Admin, osOrg, ownsandKey('b'))
	wantCode(t, "key of another OwnSand organization", err, connect.CodeInvalidArgument)

	link, err := w.setLink(w.org.Admin, osOrg, ownsandKey('a'))
	if err != nil || link.GetState() != sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE || !link.GetCredentialSet() || link.GetCredentialSetAt() == nil ||
		strings.Contains(link.String(), ownsandKey('a')) {
		t.Fatalf("link %v, %v", link, err)
	}
	// The key is stored encrypted.
	var ciphertext []byte
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT api_key_ciphertext FROM ownsand_links WHERE organization_id = $1", w.org.ID).Scan(&ciphertext); err != nil ||
		bytes.Contains(ciphertext, []byte(ownsandKey('a'))) {
		t.Fatalf("stored key: %v", err)
	}
	// Another SandRun organization cannot link the same OwnSand organization.
	other := w.env.NewOrg("bob")
	_, err = w.env.User("bob").OwnSandLink.SetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
		OrganizationId: other.ID, OwnsandOrganizationId: osOrg, OwnsandApiKey: ownsandKey('a')}))
	wantCode(t, "second SandRun organization", err, connect.CodeAlreadyExists)
	// Another OwnSand organization needs RemoveOwnSandLink first.
	_, err = w.setLink(w.org.Owner, otherOS, ownsandKey('b'))
	wantCode(t, "change of OwnSand organization", err, connect.CodeFailedPrecondition)

	// OwnSand rejects the key: the link becomes INVALID.
	w.fake.RevokeKey(osOrg)
	client, _, err := w.l.Links.Client(ctx, w.org.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListDevices(ctx); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("revoked key: %v", err)
	}
	got, err = w.env.User(w.org.Member).OwnSandLink.GetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{OrganizationId: w.org.ID}))
	if err != nil {
		t.Fatalf("get link after unauthenticated: %v", err)
	}
	if got.Msg.GetLink().GetState() != sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_INVALID {
		t.Fatalf("state after unauthenticated: %v", got.Msg.GetLink())
	}
	if _, _, err := w.l.Links.Client(ctx, w.org.ID); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("client of an invalid link: %v", err)
	}
	// A new key replaces the old one and makes the link ACTIVE again.
	w.fake.AddOrg(osOrg, ownsandKey('c'))
	w.env.Clock.Advance(time.Second)
	link2, err := w.setLink(w.org.Admin, osOrg, ownsandKey('c'))
	if err != nil || link2.GetState() != sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE || !link2.GetCredentialSetAt().AsTime().After(link.GetCredentialSetAt().AsTime()) ||
		link2.GetOwnsandLinkId() != link.GetOwnsandLinkId() {
		t.Fatalf("replace: %v %v", link2, err)
	}
	client, _, err = w.l.Links.Client(ctx, w.org.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListDevices(ctx); err != nil {
		t.Fatalf("new key: %v", err)
	}

	// Personal API keys are rejected.
	_, secret := w.env.NewAPIKey(w.org.ID, w.org.Owner)
	_, err = w.env.Bearer(secret).OwnSandLink.GetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{OrganizationId: w.org.ID}))
	wantCode(t, "personal API key", err, connect.CodePermissionDenied)

	if _, err := w.env.User(w.org.Admin).OwnSandLink.RemoveOwnSandLink(ctx, connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{OrganizationId: w.org.ID})); err != nil {
		t.Fatal(err)
	}
	_, err = w.env.User(w.org.Admin).OwnSandLink.RemoveOwnSandLink(ctx, connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{OrganizationId: w.org.ID}))
	wantCode(t, "remove twice", err, connect.CodeNotFound)
	if countAudit(t, w.env, w.org.ID, sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_SET) != 2 || countAudit(t, w.env, w.org.ID, sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_REMOVED) != 1 {
		t.Fatal("audit events")
	}
	// After the removal, any OwnSand organization can be linked.
	if _, err := w.setLink(w.org.Owner, otherOS, ownsandKey('b')); err != nil {
		t.Fatal(err)
	}
}

func TestOwnSandLinkRemovalRequiresSelectedLink(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		sameDestination bool
	}{
		{name: "different destination"},
		{name: "same destination", sameDestination: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			w := newWorkWorld(t, devsession.Timing{})
			admin := w.env.User(w.org.Admin).OwnSandLink
			owner := w.env.User(w.org.Owner).OwnSandLink
			read := func() *sandrunv1.OwnSandLink {
				t.Helper()
				resp, err := admin.GetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{OrganizationId: w.org.ID}))
				if err != nil {
					t.Fatal(err)
				}
				return resp.Msg.GetLink()
			}
			selected := read().GetOwnsandLinkId()
			if selected == "" {
				t.Fatal("link has no ID")
			}
			// This is the request shape used by existing CLI clients.
			if _, err := owner.RemoveOwnSandLink(ctx, connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{OrganizationId: w.org.ID})); err != nil {
				t.Fatal(err)
			}
			confirm := func(id string) error {
				_, err := admin.RemoveOwnSandLink(ctx, connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{
					OrganizationId: w.org.ID, ExpectedOwnsandLinkId: &id,
				}))
				return err
			}
			wantCode(t, "confirmation after removal", confirm(selected), connect.CodeFailedPrecondition)

			target, key := w.osOrg, ownsandKey('a')
			if !tc.sameDestination {
				target, key = api.NewID(), ownsandKey('b')
			}
			w.fake.AddOrg(target, key)
			w.fake.Update(target, func(org *ownsandfake.Org) { org.MaxSandboxes = 1 })
			replacement, err := w.setLink(w.org.Owner, target, key)
			if err != nil || replacement.GetOwnsandLinkId() == "" || replacement.GetOwnsandLinkId() == selected {
				t.Fatalf("replacement = %v, err = %v", replacement, err)
			}

			profileID := w.createProfile(t, devProfileProto("unlink", 0, 0))
			member := w.env.User(w.org.Member)
			runningID := w.createSession(t, member, profileID).GetDevSessionId()
			running := w.waitState(t, runningID, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
			w.env.StopBackground()
			queued := w.createSession(t, member, profileID)
			runner := w.runner(t, running.GetRunnerId())
			deleteCalls := w.fake.Calls("DeleteSandbox")
			action := sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_REMOVED
			auditCount := countAudit(t, w.env, w.org.ID, action)

			wantCode(t, "malformed confirmation", confirm(""), connect.CodeInvalidArgument)
			wantCode(t, "stale confirmation", confirm(selected), connect.CodeFailedPrecondition)
			var claimed bool
			err = w.env.DB.Pool.QueryRow(ctx, `SELECT removing OR removal_token IS NOT NULL
				FROM ownsand_links WHERE organization_id = $1`, w.org.ID).Scan(&claimed)
			if err != nil || claimed {
				t.Fatalf("replacement removal claim = %t, err = %v", claimed, err)
			}
			if !proto.Equal(read(), replacement) ||
				!proto.Equal(w.session(t, runningID), running) ||
				w.session(t, queued.GetDevSessionId()).GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED ||
				!proto.Equal(w.runner(t, running.GetRunnerId()), runner) ||
				w.fake.Calls("DeleteSandbox") != deleteCalls ||
				countAudit(t, w.env, w.org.ID, action) != auditCount {
				t.Fatal("stale removal changed the link, work, provider calls or audit")
			}

			currentID := read().GetOwnsandLinkId()
			if err := confirm(currentID); err != nil || read() != nil ||
				countAudit(t, w.env, w.org.ID, action) != auditCount+1 ||
				w.fake.Calls("DeleteSandbox") <= deleteCalls ||
				w.session(t, queued.GetDevSessionId()).GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED {
				t.Fatalf("fresh removal did not remove the link and clean up work: %v", err)
			}
			t.Log("Legacy unlink succeeded. Stale unlink preserved the replacement, work, provider state and audit. Fresh unlink succeeded and cleaned up work.")
		})
	}
}

func TestOwnSandLinkReplacementRequiresSelectedLinkAtWrite(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		recreate bool
	}{
		{name: "removed"},
		{name: "recreated to the same OwnSand organization", recreate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := ownsandfake.New()
			started := make(chan struct{}, 1)
			release := make(chan struct{})
			var holdValidation atomic.Bool
			factory := capacityListDevicesFactory{Fake: fake, beforeList: func(ctx context.Context, key string) error {
				if key != ownsandKey('b') || !holdValidation.CompareAndSwap(true, false) {
					return nil
				}
				started <- struct{}{}
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}}
			w := newWorkWorldWithProvider(t, devsession.Timing{}, fake, factory)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			admin := w.env.User(w.org.Admin).OwnSandLink
			owner := w.env.User(w.org.Owner).OwnSandLink
			read := func() *sandrunv1.OwnSandLink {
				t.Helper()
				resp, err := admin.GetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{OrganizationId: w.org.ID}))
				if err != nil {
					t.Fatal(err)
				}
				return resp.Msg.GetLink()
			}
			set := func(expectedID, key string) (*sandrunv1.OwnSandLink, error) {
				resp, err := admin.SetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
					OrganizationId: w.org.ID, OwnsandOrganizationId: w.osOrg, OwnsandApiKey: key, ExpectedOwnsandLinkId: &expectedID,
				}))
				if err != nil {
					return nil, err
				}
				return resp.Msg.GetLink(), nil
			}
			selected := read().GetOwnsandLinkId()
			fake.AddOrg(w.osOrg, ownsandKey('b'))
			holdValidation.Store(true)
			done := make(chan error, 1)
			go func() {
				_, err := set(selected, ownsandKey('b'))
				done <- err
			}()
			select {
			case <-started:
			case err := <-done:
				t.Fatalf("replacement finished before validation was released: %v", err)
			case <-ctx.Done():
				t.Fatal("replacement did not reach OwnSand")
			}

			if _, err := owner.RemoveOwnSandLink(ctx, connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{OrganizationId: w.org.ID})); err != nil {
				t.Fatal(err)
			}
			var current *sandrunv1.OwnSandLink
			var ciphertext []byte
			storedKey := func() []byte {
				t.Helper()
				var key []byte
				if err := w.env.DB.Pool.QueryRow(ctx, "SELECT api_key_ciphertext FROM ownsand_links WHERE organization_id = $1", w.org.ID).Scan(&key); err != nil {
					t.Fatal(err)
				}
				return key
			}
			if tc.recreate {
				fake.AddOrg(w.osOrg, ownsandKey('c'))
				var err error
				current, err = w.setLink(w.org.Owner, w.osOrg, ownsandKey('c'))
				if err != nil || current.GetOwnsandLinkId() == selected {
					t.Fatalf("recreate link: %v, %v", current, err)
				}
				ciphertext = storedKey()
				// Let the held request finish successfully at the provider.
				fake.AddOrg(w.osOrg, ownsandKey('b'))
			}
			action := sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_SET
			before := countAudit(t, w.env, w.org.ID, action)

			close(release)
			select {
			case err := <-done:
				wantCode(t, "stale replacement at write", err, connect.CodeFailedPrecondition)
			case <-ctx.Done():
				t.Fatal("replacement did not finish")
			}
			_, err := set(selected, ownsandKey('b'))
			wantCode(t, "stale replacement at read", err, connect.CodeFailedPrecondition)
			if !proto.Equal(read(), current) || countAudit(t, w.env, w.org.ID, action) != before {
				t.Fatal("stale replacement changed the link or audit")
			}
			if tc.recreate {
				if !bytes.Equal(storedKey(), ciphertext) {
					t.Fatal("stale replacement changed the stored credential")
				}
				fresh, err := set(current.GetOwnsandLinkId(), ownsandKey('b'))
				if err != nil || fresh.GetOwnsandLinkId() != current.GetOwnsandLinkId() ||
					bytes.Equal(storedKey(), ciphertext) || countAudit(t, w.env, w.org.ID, action) != before+1 {
					t.Fatalf("fresh replacement did not change the credential on the same link: %v, %v", fresh, err)
				}
			}
			_, err = set("", ownsandKey('b'))
			wantCode(t, "explicit empty link ID", err, connect.CodeInvalidArgument)
			t.Log("The loopback Connect RPC rejected a replacement whose selected link changed during provider validation. The link, stored key and audit were preserved.")
		})
	}
}

func TestOwnSandLinkValidationRateLimit(t *testing.T) {
	t.Parallel()
	var env *testenv.Env
	now := func() time.Time { return env.Clock.Now() }
	limits := testenv.GenerousLimits(now)
	limits.PerUser = ratelimit.New(10.0/60, 10, now)
	w := &world{fake: ownsandfake.New(), l: &layers.Layers{}}
	env = testenv.New(t, testenv.WithLayers(w.fake, w.l), testenv.WithLimits(limits))
	w.env = env
	w.org = env.NewOrg("alice")
	osOrg := api.NewID()
	w.fake.AddOrg(osOrg, ownsandKey('a'))
	for i := 0; i < 10; i++ {
		_, err := w.setLink(w.org.Admin, osOrg, ownsandKey('z'))
		wantCode(t, "wrong key", err, connect.CodeInvalidArgument)
	}
	_, err := w.setLink(w.org.Admin, osOrg, ownsandKey('a'))
	wantCode(t, "11th validation", err, connect.CodeResourceExhausted)
	if n := w.fake.Calls("ListDevices"); n != 10 {
		t.Fatalf("%d validations reached OwnSand", n)
	}
}

// The production clock has sub-microsecond precision, and PostgreSQL stores
// microseconds; setting and replacing the key must still succeed.
func TestOwnSandLinkWithSubMicrosecondClock(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	osOrg := api.NewID()
	w.fake.AddOrg(osOrg, ownsandKey('a'))
	w.env.Clock.Advance(1500 * time.Nanosecond)
	if _, err := w.setLink(w.org.Admin, osOrg, ownsandKey('a')); err != nil {
		t.Fatalf("set: %v", err)
	}
	w.fake.AddOrg(osOrg, ownsandKey('b'))
	w.env.Clock.Advance(time.Second + 700*time.Nanosecond)
	if _, err := w.setLink(w.org.Admin, osOrg, ownsandKey('b')); err != nil {
		t.Fatalf("replace: %v", err)
	}
}

func TestOwnSandLinkCredentialTimesFollowWriteOrder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		replace bool
	}{
		{name: "insert then upsert"},
		{name: "replace selected link", replace: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, testenv.WithPoolCapacityAtLeast(t, 2))
			w.env.StopBackground()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			target := api.NewID()
			admin := w.env.User(w.org.Admin).OwnSandLink
			var expectedID *string
			set := func(key string) (*sandrunv1.OwnSandLink, error) {
				resp, err := admin.SetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
					OrganizationId: w.org.ID, OwnsandOrganizationId: target, OwnsandApiKey: key, ExpectedOwnsandLinkId: expectedID,
				}))
				if err != nil {
					return nil, err
				}
				return resp.Msg.GetLink(), nil
			}
			var createdAt time.Time
			if tc.replace {
				initialKey := ownsandKey('a')
				w.fake.AddOrg(target, initialKey)
				initial, err := set(initialKey)
				if err != nil {
					t.Fatal(err)
				}
				id := initial.GetOwnsandLinkId()
				expectedID = &id
				createdAt = initial.GetCreateTime().AsTime()
				w.env.Clock.Advance(time.Second)
			}

			type result struct {
				link *sandrunv1.OwnSandLink
				err  error
			}
			startSet := func(key string) <-chan result {
				w.fake.AddOrg(target, key)
				done := make(chan result, 1)
				go func() {
					link, err := set(key)
					done <- result{link, err}
				}()
				return done
			}
			waitSet := func(done <-chan result) *sandrunv1.OwnSandLink {
				t.Helper()
				select {
				case out := <-done:
					if out.err != nil {
						t.Fatal(out.err)
					}
					return out.link
				case <-ctx.Done():
					t.Fatal(ctx.Err())
					return nil
				}
			}

			// Pause the first RPC after it writes the link and before it commits.
			// The lock is held outside the application pool, and the pool keeps a
			// connection for each of the two concurrent RPCs even when the test
			// database URL sets pool_max_conns=1.
			audit := holdTxOutsidePool(t, w.env, "LOCK TABLE audit_events IN SHARE MODE")
			firstTime := w.env.Clock.Now()
			first := startSet(ownsandKey('b'))
			firstPID := waitForLockWaiter(t, w.env, lockWait{blockerPID: audit.pid, query: "INSERT INTO audit_events"})
			second := startSet(ownsandKey('c'))
			waitForLockWaiter(t, w.env, lockWait{blockerPID: firstPID})
			w.env.Clock.Advance(time.Second)
			secondTime := w.env.Clock.Now()
			audit.commit()
			firstLink, secondLink := waitSet(first), waitSet(second)
			if !tc.replace {
				createdAt = firstTime
			}
			if !firstLink.GetCredentialSetAt().AsTime().Equal(firstTime) || !secondLink.GetCredentialSetAt().AsTime().Equal(secondTime) {
				t.Fatalf("credential times = %s, %s, want %s, %s",
					firstLink.GetCredentialSetAt().AsTime(), secondLink.GetCredentialSetAt().AsTime(), firstTime, secondTime)
			}
			if firstLink.GetOwnsandLinkId() != secondLink.GetOwnsandLinkId() ||
				(expectedID != nil && secondLink.GetOwnsandLinkId() != *expectedID) ||
				!firstLink.GetCreateTime().AsTime().Equal(createdAt) || !secondLink.GetCreateTime().AsTime().Equal(createdAt) {
				t.Fatal("key replacement changed the link ID or creation time")
			}
			get, err := admin.GetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{OrganizationId: w.org.ID}))
			if err != nil || !proto.Equal(get.Msg.GetLink(), secondLink) {
				t.Fatalf("Get after second Set = %v, err = %v, want %v", get, err, secondLink)
			}

			w.env.Clock.Advance(-3 * time.Second)
			thirdLink := waitSet(startSet(ownsandKey('d')))
			if !proto.Equal(thirdLink, secondLink) {
				t.Fatalf("Set after clock moved backwards = %v, want %v", thirdLink, secondLink)
			}
			// The fake accepts only the newest key, so a client read proves that the
			// third Set stored its key even though the link metadata is unchanged.
			client, _, err := w.l.Links.Client(ctx, w.org.ID)
			if err != nil {
				t.Fatalf("Client after clock moved backwards: %v", err)
			}
			if _, err := client.ListDevices(ctx); err != nil {
				t.Fatalf("ListDevices with the third key: %v", err)
			}
		})
	}
}

// A removal whose deletion transaction fails keeps the link and clears the
// removal mark, so the link stays dispatchable and accepts a new key.
func TestOwnSandLinkRemovalFailureClearsMark(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	osOrg := api.NewID()
	w.fake.AddOrg(osOrg, ownsandKey('a'))
	if _, err := w.setLink(w.org.Admin, osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	var hookCalls atomic.Int32
	w.l.Links.OnRemoval(link.RemovalHook{
		Name: "fail",
		InTx: func(context.Context, pgx.Tx, string) (func(context.Context), error) {
			hookCalls.Add(1)
			return nil, errors.New("deletion failed")
		},
	})
	_, err := w.env.User(w.org.Admin).OwnSandLink.RemoveOwnSandLink(ctx, connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{OrganizationId: w.org.ID}))
	wantCode(t, "failed removal", err, connect.CodeInternal)
	// The failure must come from the deletion hook, not from an earlier
	// rejection, and the hook must run exactly once.
	if got := hookCalls.Load(); got != 1 {
		t.Fatalf("failing removal hook calls = %d, want 1", got)
	}
	lk, ok, err := w.l.Links.Get(ctx, w.env.DB.Pool, w.org.ID)
	if err != nil || !ok || lk.Removing || !lk.Dispatchable() {
		t.Fatalf("link after failed removal: %+v %v %v", lk, ok, err)
	}
	w.fake.AddOrg(osOrg, ownsandKey('b'))
	w.env.Clock.Advance(time.Second)
	if _, err := w.setLink(w.org.Admin, osOrg, ownsandKey('b')); err != nil {
		t.Fatalf("new key after failed removal: %v", err)
	}
}
