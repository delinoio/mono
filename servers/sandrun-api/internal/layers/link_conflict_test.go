// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// errorDetailNames returns the full names of the typed details of err.
func errorDetailNames(t *testing.T, err error) []protoreflect.FullName {
	t.Helper()
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return nil
	}
	var names []protoreflect.FullName
	for _, d := range ce.Details() {
		value, derr := d.Value()
		if derr != nil {
			t.Fatalf("decode error detail: %v", derr)
		}
		names = append(names, value.ProtoReflect().Descriptor().FullName())
	}
	return names
}

// wantLinkConflict asserts a failed_precondition with exactly the typed detail
// of want.
func wantLinkConflict(t *testing.T, what string, err error, want proto.Message) {
	t.Helper()
	wantCode(t, what, err, connect.CodeFailedPrecondition)
	names := errorDetailNames(t, err)
	if len(names) != 1 || names[0] != want.ProtoReflect().Descriptor().FullName() {
		t.Fatalf("%s: details %v, want only %s", what, names, want.ProtoReflect().Descriptor().FullName())
	}
}

func storedLinkKey(t *testing.T, w *world) []byte {
	t.Helper()
	var key []byte
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT api_key_ciphertext FROM ownsand_links WHERE organization_id = $1", w.org.ID).Scan(&key); err != nil {
		t.Fatal(err)
	}
	return key
}

// newGatedLinkWorld returns a world without a link whose OwnSand validation of
// the key gated by hold blocks until release is closed.
func newGatedLinkWorld(t *testing.T, gatedKey string) (w *world, hold *atomic.Bool, started chan struct{}, release chan struct{}) {
	t.Helper()
	fake := ownsandfake.New()
	hold = &atomic.Bool{}
	started = make(chan struct{}, 1)
	release = make(chan struct{})
	factory := capacityListDevicesFactory{Fake: fake, beforeList: func(ctx context.Context, key string) error {
		if key != gatedKey || !hold.CompareAndSwap(true, false) {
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
	w = &world{fake: fake, l: &layers.Layers{}}
	w.env = testenv.New(t, testenv.WithLayerOptions(layers.Options{OwnSand: factory}, w.l))
	w.org = w.env.NewOrg("alice")
	return w, hold, started, release
}

func TestOwnSandLinkCreateOnlyLeavesCompetingLinkUnchanged(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := t.Context()
	admin := w.env.User(w.org.Admin).OwnSandLink
	osOrg := api.NewID()
	w.fake.AddOrg(osOrg, ownsandKey('a'))
	set := func(createOnly bool, expectedID *string, key string) (*sandrunv1.OwnSandLink, error) {
		resp, err := admin.SetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
			OrganizationId: w.org.ID, OwnsandOrganizationId: osOrg, OwnsandApiKey: key,
			ExpectedOwnsandLinkId: expectedID, CreateOnly: createOnly,
		}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetLink(), nil
	}
	read := func() *sandrunv1.OwnSandLink {
		t.Helper()
		resp, err := admin.GetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{OrganizationId: w.org.ID}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg.GetLink()
	}
	action := sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_SET

	id := api.NewID()
	_, err := set(true, &id, ownsandKey('a'))
	wantCode(t, "create_only with an expected ID", err, connect.CodeInvalidArgument)
	if read() != nil || countAudit(t, w.env, w.org.ID, action) != 0 {
		t.Fatal("rejected request changed the link or audit")
	}

	// Without a link, create_only creates it like the default request.
	created, err := set(true, nil, ownsandKey('a'))
	if err != nil || created.GetOwnsandLinkId() == "" || countAudit(t, w.env, w.org.ID, action) != 1 {
		t.Fatalf("create_only without a link: %v, %v", created, err)
	}
	winnerKey := storedLinkKey(t, w)

	// A competing link that exists before the submit stays unchanged, even for
	// a key that OwnSand accepts, and the conflict has its own detail.
	w.fake.AddOrg(osOrg, ownsandKey('b'))
	w.env.Clock.Advance(time.Second)
	_, err = set(true, nil, ownsandKey('b'))
	wantLinkConflict(t, "create_only over an existing link", err, &sandrunv1.OwnSandLinkAlreadyExists{})
	if !proto.Equal(read(), created) || !bytes.Equal(storedLinkKey(t, w), winnerKey) || countAudit(t, w.env, w.org.ID, action) != 1 {
		t.Fatal("create_only changed the competing link, its key or audit")
	}

	// A link that SandRun is removing is still a competing link.
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE ownsand_links SET removing = true WHERE organization_id = $1", w.org.ID); err != nil {
		t.Fatal(err)
	}
	_, err = set(true, nil, ownsandKey('b'))
	wantLinkConflict(t, "create_only over a removing link", err, &sandrunv1.OwnSandLinkAlreadyExists{})
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE ownsand_links SET removing = false WHERE organization_id = $1", w.org.ID); err != nil {
		t.Fatal(err)
	}

	// The default request still replaces the key of the current link, and a
	// replacement with the selected ID is unchanged.
	replaced, err := set(false, nil, ownsandKey('b'))
	if err != nil || replaced.GetOwnsandLinkId() != created.GetOwnsandLinkId() || bytes.Equal(storedLinkKey(t, w), winnerKey) || countAudit(t, w.env, w.org.ID, action) != 2 {
		t.Fatalf("default upsert: %v, %v", replaced, err)
	}
	selected := created.GetOwnsandLinkId()
	w.env.Clock.Advance(time.Second)
	replaced, err = set(false, &selected, ownsandKey('b'))
	if err != nil || replaced.GetOwnsandLinkId() != selected || countAudit(t, w.env, w.org.ID, action) != 3 {
		t.Fatalf("explicit replacement: %v, %v", replaced, err)
	}

	// The cross-organization collision keeps already_exists.
	other := w.env.NewOrg("bob")
	_, err = w.env.User("bob").OwnSandLink.SetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
		OrganizationId: other.ID, OwnsandOrganizationId: osOrg, OwnsandApiKey: ownsandKey('b'), CreateOnly: true}))
	wantCode(t, "create_only for an OwnSand organization linked elsewhere", err, connect.CodeAlreadyExists)
	if names := errorDetailNames(t, err); len(names) != 0 {
		t.Fatalf("cross-organization collision details %v, want none", names)
	}
}

func TestOwnSandLinkCreateOnlyConflictsWithLinkCommittedDuringValidation(t *testing.T) {
	t.Parallel()
	w, hold, started, release := newGatedLinkWorld(t, ownsandKey('b'))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	osOrg := api.NewID()
	w.fake.AddOrg(osOrg, ownsandKey('b'))
	admin := w.env.User(w.org.Admin).OwnSandLink

	hold.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := admin.SetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
			OrganizationId: w.org.ID, OwnsandOrganizationId: osOrg, OwnsandApiKey: ownsandKey('b'), CreateOnly: true}))
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("create finished before validation was released: %v", err)
	case <-ctx.Done():
		t.Fatal("create did not reach OwnSand")
	}

	// A competing link commits while the held request validates its key.
	w.fake.AddOrg(osOrg, ownsandKey('c'))
	winner, err := w.setLink(w.org.Admin, osOrg, ownsandKey('c'))
	if err != nil {
		t.Fatal(err)
	}
	winnerKey := storedLinkKey(t, w)
	action := sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_SET
	before := countAudit(t, w.env, w.org.ID, action)
	// OwnSand accepts the held key when it is released.
	w.fake.AddOrg(osOrg, ownsandKey('b'))

	close(release)
	select {
	case err := <-done:
		wantLinkConflict(t, "stale create", err, &sandrunv1.OwnSandLinkAlreadyExists{})
	case <-ctx.Done():
		t.Fatal("create did not finish")
	}
	resp, err := admin.GetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{OrganizationId: w.org.ID}))
	if err != nil || !proto.Equal(resp.Msg.GetLink(), winner) || !bytes.Equal(storedLinkKey(t, w), winnerKey) || countAudit(t, w.env, w.org.ID, action) != before {
		t.Fatalf("stale create changed the winner, its key or audit: %v", err)
	}
}

func TestOwnSandLinkRemovalInProgressDetail(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// markDuringValidation starts the removal after the pre-check, while
		// the request validates its key.
		markDuringValidation bool
		withExpectedID       bool
	}{
		{name: "expected ID before validation", withExpectedID: true},
		{name: "default request before validation"},
		{name: "expected ID during validation", withExpectedID: true, markDuringValidation: true},
		{name: "default request during validation", markDuringValidation: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w, hold, started, release := newGatedLinkWorld(t, ownsandKey('b'))
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			osOrg := api.NewID()
			w.fake.AddOrg(osOrg, ownsandKey('a'))
			link, err := w.setLink(w.org.Admin, osOrg, ownsandKey('a'))
			if err != nil {
				t.Fatal(err)
			}
			w.fake.AddOrg(osOrg, ownsandKey('b'))
			keyBefore := storedLinkKey(t, w)
			action := sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_SET
			auditBefore := countAudit(t, w.env, w.org.ID, action)
			markRemoving := func() {
				t.Helper()
				if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE ownsand_links SET removing = true WHERE organization_id = $1", w.org.ID); err != nil {
					t.Fatal(err)
				}
			}
			req := &sandrunv1.SetOwnSandLinkRequest{OrganizationId: w.org.ID, OwnsandOrganizationId: osOrg, OwnsandApiKey: ownsandKey('b')}
			if tc.withExpectedID {
				id := link.GetOwnsandLinkId()
				req.ExpectedOwnsandLinkId = &id
			}
			admin := w.env.User(w.org.Admin).OwnSandLink
			var got error
			if tc.markDuringValidation {
				hold.Store(true)
				done := make(chan error, 1)
				go func() {
					_, err := admin.SetOwnSandLink(ctx, connect.NewRequest(req))
					done <- err
				}()
				select {
				case <-started:
				case err := <-done:
					t.Fatalf("request finished before validation was released: %v", err)
				case <-ctx.Done():
					t.Fatal("request did not reach OwnSand")
				}
				markRemoving()
				close(release)
				select {
				case got = <-done:
				case <-ctx.Done():
					t.Fatal("request did not finish")
				}
			} else {
				markRemoving()
				_, got = admin.SetOwnSandLink(ctx, connect.NewRequest(req))
			}
			wantLinkConflict(t, "removing link", got, &sandrunv1.OwnSandLinkRemovalInProgress{})
			if !bytes.Equal(storedLinkKey(t, w), keyBefore) || countAudit(t, w.env, w.org.ID, action) != auditBefore {
				t.Fatal("blocked request changed the stored key or audit")
			}
		})
	}
}

func TestOwnSandLinkChangedLinkKeepsPlainConflict(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := t.Context()
	osOrg := api.NewID()
	w.fake.AddOrg(osOrg, ownsandKey('a'))
	if _, err := w.setLink(w.org.Admin, osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]string{"different link": api.NewID()} {
		_, err := w.env.User(w.org.Admin).OwnSandLink.SetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
			OrganizationId: w.org.ID, OwnsandOrganizationId: osOrg, OwnsandApiKey: ownsandKey('a'), ExpectedOwnsandLinkId: &id}))
		wantCode(t, name, err, connect.CodeFailedPrecondition)
		if names := errorDetailNames(t, err); len(names) != 0 {
			t.Fatalf("%s: details %v, want none", name, names)
		}
	}
}
