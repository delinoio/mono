// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun/sandrunfake"
)

func TestAuthentication(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	req := &pb.GetOrganizationSettingsRequest{OrganizationId: e.org}
	for name, token := range map[string]string{
		"garbage":  "x",
		"scope":    e.token(alice, func(c map[string]any) { c["scope"] = "openid" }),
		"audience": e.token(alice, func(c map[string]any) { c["aud"] = "https://sandrun.api.delino.io" }),
		"machine":  e.token("app", func(c map[string]any) { c["client_id"] = "app" }),
	} {
		t.Run(name, func(t *testing.T) {
			fails(t, connect.CodeUnauthenticated, e.with(token).orgs.GetOrganizationSettings, req)
		})
	}
	if calls := e.fake.Calls(); len(calls) != 0 {
		t.Fatal(calls)
	}
}

// Every RPC of an organization makes the membership lookup first, and nothing
// else after a lookup that did not confirm the caller.
func TestDirectoryAdmission(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	org, id := e.org, dbtest.ID(t)
	type rpcCall struct {
		name string
		run  func(api4, context.Context) error
	}
	unary := func(name string, fn func(api4, context.Context) error) rpcCall { return rpcCall{name, fn} }
	calls := []rpcCall{
		unary("GetOrganizationSettings", func(c api4, ctx context.Context) error {
			_, err := c.orgs.GetOrganizationSettings(ctx, connect.NewRequest(&pb.GetOrganizationSettingsRequest{OrganizationId: org}))
			return err
		}),
		unary("UpdateOrganizationSettings", func(c api4, ctx context.Context) error {
			_, err := c.orgs.UpdateOrganizationSettings(ctx, connect.NewRequest(&pb.UpdateOrganizationSettingsRequest{OrganizationId: org, UpdateMask: mask("allowed_runner_profile_ids")}))
			return err
		}),
		unary("AllowRunnerProfile", func(c api4, ctx context.Context) error {
			_, err := c.orgs.AllowRunnerProfile(ctx, connect.NewRequest(&pb.AllowRunnerProfileRequest{OrganizationId: org, RunnerProfileId: e.profile}))
			return err
		}),
		unary("ListRunnerProfiles", func(c api4, ctx context.Context) error {
			_, err := c.orgs.ListRunnerProfiles(ctx, connect.NewRequest(&pb.ListRunnerProfilesRequest{OrganizationId: org}))
			return err
		}),
		unary("SetVendorCredential", func(c api4, ctx context.Context) error {
			_, err := c.creds.SetVendorCredential(ctx, connect.NewRequest(&pb.SetVendorCredentialRequest{OrganizationId: org, Scope: 2, Vendor: 1, Kind: 1, Value: []byte("k")}))
			return err
		}),
		unary("ListVendorCredentials", func(c api4, ctx context.Context) error {
			_, err := c.creds.ListVendorCredentials(ctx, connect.NewRequest(&pb.ListVendorCredentialsRequest{OrganizationId: org}))
			return err
		}),
		unary("SetSessionSecret", func(c api4, ctx context.Context) error {
			_, err := c.creds.SetSessionSecret(ctx, connect.NewRequest(&pb.SetSessionSecretRequest{OrganizationId: org, Name: "A", Value: "b"}))
			return err
		}),
		unary("CreateSession", func(c api4, ctx context.Context) error {
			_, err := c.CreateSession(ctx, connect.NewRequest(e.creation("hi")))
			return err
		}),
		unary("ListSessions", func(c api4, ctx context.Context) error {
			_, err := c.ListSessions(ctx, connect.NewRequest(&pb.ListSessionsRequest{OrganizationId: org}))
			return err
		}),
		unary("DeleteSession", func(c api4, ctx context.Context) error {
			_, err := c.DeleteSession(ctx, connect.NewRequest(&pb.DeleteSessionRequest{OrganizationId: org, SessionId: id}))
			return err
		}),
		unary("WatchSessions", func(c api4, ctx context.Context) error {
			s, err := c.WatchSessions(ctx, connect.NewRequest(&pb.WatchSessionsRequest{OrganizationId: org}))
			if err != nil {
				return err
			}
			defer s.Close()
			s.Receive()
			return s.Err()
		}),
	}
	secrets, creds, settings := e.count("session_secrets"), e.count("vendor_credentials"), e.count("organization_settings")
	for _, c := range calls {
		for _, mode := range []string{"not_found", "unavailable", "unauthenticated"} {
			t.Run(c.name+"/"+mode, func(t *testing.T) {

				want := connect.CodeUnavailable
				user := alice
				switch mode {
				case "not_found":
					user, want = dave, connect.CodeNotFound
				case "unavailable":
					e.fake.Before("CheckProductAccess", func(context.Context, sandrunfake.Call) error {
						return connect.NewError(connect.CodeUnavailable, errors.New("down"))
					})
				default:
					e.fake.Before("CheckProductAccess", func(context.Context, sandrunfake.Call) error {
						return connect.NewError(connect.CodeUnauthenticated, errors.New("machine token"))
					})
				}
				defer e.fake.Before("CheckProductAccess", nil)
				before := len(e.fake.Calls())
				if err := c.run(e.as(user), t.Context()); connect.CodeOf(err) != want {
					t.Fatal(err)
				}
				if got := e.fake.Calls()[before:]; len(got) != 1 || got[0].RPC != "CheckProductAccess" || got[0].User != user || got[0].Org != org {
					t.Fatal(got)
				}
			})
		}
	}
	if e.count("session_secrets") != secrets || e.count("vendor_credentials") != creds || e.count("sessions") != 0 ||
		e.count("session_creation_intents") != 0 || e.count("organization_settings") != settings {
		t.Fatal("a rejected call changed data")
	}
	// A fresh grant is required even after a successful call or a denial.
	before := len(e.fake.Calls())
	c := e.as(carol)
	call(t, c.orgs.ListRunnerProfiles, &pb.ListRunnerProfilesRequest{OrganizationId: org})
	call(t, c.creds.ListSessionSecrets, &pb.ListSessionSecretsRequest{OrganizationId: org})
	fails(t, connect.CodeNotFound, e.as(dave).orgs.GetOrganizationSettings, &pb.GetOrganizationSettingsRequest{OrganizationId: org})
	fails(t, connect.CodeNotFound, e.as(dave).orgs.GetOrganizationSettings, &pb.GetOrganizationSettingsRequest{OrganizationId: org})
	var names []string
	for _, c := range e.fake.Calls()[before:] {
		names = append(names, c.RPC+" "+c.User)
	}
	if !slices.Equal(names, []string{"CheckProductAccess carol", "ListDevSessionProfiles carol", "CheckProductAccess carol", "CheckProductAccess dave", "CheckProductAccess dave"}) {
		t.Fatal(names)
	}
	next := dbtest.ID(t)
	e.fake.SetProfiles(org, sandrunfake.Profile(e.profile), sandrunfake.Profile(next))
	before = len(e.fake.Calls())
	call(t, e.as(alice).orgs.AllowRunnerProfile, &pb.AllowRunnerProfileRequest{OrganizationId: org, RunnerProfileId: next})
	if got := e.fake.Calls()[before:]; len(got) != 2 || got[0].RPC != "CheckProductAccess" || got[1].RPC != "ListDevSessionProfiles" {
		t.Fatal(got)
	}
	fails(t, connect.CodeInvalidArgument, c.orgs.GetOrganizationSettings, &pb.GetOrganizationSettingsRequest{OrganizationId: "x"})
}

func TestOrganizations(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for range 2 {
		id := dbtest.ID(t)
		e.fake.SetMember(id, carol, sandrunv1.Role_ROLE_OWNER)
	}
	c := e.as(carol)
	page := call(t, c.orgs.ListOrganizations, &pb.ListOrganizationsRequest{})
	rest := call(t, c.orgs.ListOrganizations, &pb.ListOrganizationsRequest{PageToken: page.NextPageToken})
	if len(page.Organizations) != 2 || page.NextPageToken == "" || len(rest.Organizations) != 1 || rest.NextPageToken != "" || page.Organizations[0].CallerRole != pb.Role_ROLE_MEMBER {
		t.Fatal(page, rest)
	}
	if n := len(e.fake.Calls("ListProductOrganizations")); n != 2 {
		t.Fatal(n)
	}
	e.fake.Before("ListProductOrganizations", func(context.Context, sandrunfake.Call) error {
		return connect.NewError(connect.CodeInternal, errors.New("secret detail"))
	})
	if msg := fails(t, connect.CodeUnavailable, c.orgs.ListOrganizations, &pb.ListOrganizationsRequest{}); strings.Contains(msg, "detail") {
		t.Fatal(msg)
	}
}

func TestSettings(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	get := func() *pb.OrganizationSettings {
		return call(t, e.as(carol).orgs.GetOrganizationSettings, &pb.GetOrganizationSettingsRequest{OrganizationId: e.org}).Settings
	}
	if v := get(); v.PauseDelay.AsDuration() != 10*time.Minute || v.PausedSessionRetention.GetDuration().AsDuration() != 30*24*time.Hour || len(v.AllowedRunnerProfileIds) != 0 || v.UpdateTime != nil {
		t.Fatal(v)
	}
	update := func(v *pb.OrganizationSettings, paths ...string) *pb.UpdateOrganizationSettingsRequest {
		return &pb.UpdateOrganizationSettingsRequest{OrganizationId: e.org, Settings: v, UpdateMask: mask(paths...)}
	}
	delay := func(d time.Duration) *pb.OrganizationSettings {
		return &pb.OrganizationSettings{PauseDelay: durationpb.New(d)}
	}
	keep := func(d time.Duration) *pb.OrganizationSettings {
		return &pb.OrganizationSettings{PausedSessionRetention: &pb.PausedSessionRetention{Retention: &pb.PausedSessionRetention_Duration{Duration: durationpb.New(d)}}}
	}
	fails(t, connect.CodePermissionDenied, e.as(carol).orgs.UpdateOrganizationSettings, update(delay(time.Hour), "pause_delay"))
	const day = 24 * time.Hour
	for _, bad := range []*pb.UpdateOrganizationSettingsRequest{
		update(delay(59*time.Second), "pause_delay"), update(delay(day+time.Second), "pause_delay"), update(delay(time.Minute+1), "pause_delay"),
		update(keep(23*time.Hour), "paused_session_retention"), update(keep(366*day), "paused_session_retention"), update(keep(day+time.Second), "paused_session_retention"),
		update(delay(time.Hour)), update(delay(time.Hour), "update_time"), update(&pb.OrganizationSettings{OrganizationId: dbtest.ID(t)}, "pause_delay"),
		update(&pb.OrganizationSettings{PausedSessionRetention: &pb.PausedSessionRetention{Retention: &pb.PausedSessionRetention_Unlimited{}}}, "paused_session_retention"),
	} {
		fails(t, connect.CodeInvalidArgument, e.as(alice).orgs.UpdateOrganizationSettings, bad)
	}
	if e.count("organization_settings") != 0 {
		t.Fatal("a rejected update left a row")
	}
	for _, d := range []time.Duration{time.Minute, day} {
		if v := e.settings(delay(d), "pause_delay"); v.PauseDelay.AsDuration() != d {
			t.Fatal(v)
		}
	}
	e.settings(keep(365*day), "paused_session_retention")
	v := e.settings(&pb.OrganizationSettings{PausedSessionRetention: &pb.PausedSessionRetention{Retention: &pb.PausedSessionRetention_Unlimited{Unlimited: true}}}, "paused_session_retention")
	if !v.PausedSessionRetention.GetUnlimited() || v.PauseDelay.AsDuration() != day || v.UpdateTime == nil || !get().PausedSessionRetention.GetUnlimited() {
		t.Fatal(v)
	}
	if v = e.settings(nil, "paused_session_retention", "pause_delay"); v.PausedSessionRetention.GetDuration().AsDuration() != 30*day || v.PauseDelay.AsDuration() != 10*time.Minute {
		t.Fatal(v)
	}
}

func TestAllowRunnerProfile(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	p, q, removed, assistant, ineligible := dbtest.ID(t), dbtest.ID(t), dbtest.ID(t), dbtest.ID(t), dbtest.ID(t)
	limited := sandrunfake.Profile(ineligible)
	limited.MaxTtl = durationpb.New(time.Hour)
	e.fake.SetProfiles(e.org, sandrunfake.Profile(p), sandrunfake.Profile(q), sandrunfake.Profile(removed), sandrunfake.Profile(assistant), limited)
	manager := e.as(alice).orgs
	member := e.as(carol).orgs
	req := func(id string) *pb.AllowRunnerProfileRequest {
		return &pb.AllowRunnerProfileRequest{OrganizationId: e.org, RunnerProfileId: id}
	}
	get := func() *pb.OrganizationSettings {
		return call(t, member.GetOrganizationSettings, &pb.GetOrganizationSettingsRequest{OrganizationId: e.org}).Settings
	}
	fails(t, connect.CodeInvalidArgument, manager.AllowRunnerProfile, req(dbtest.ID(t)))
	if e.count("organization_settings") != 0 {
		t.Fatal("a rejected add left a settings row")
	}

	e.settings(&pb.OrganizationSettings{AllowedRunnerProfileIds: []string{p, removed}}, "allowed_runner_profile_ids")
	// Lino has read the first list when another manager adds q and removes a profile.
	saved := e.settings(&pb.OrganizationSettings{
		AllowedRunnerProfileIds: []string{p, q},
		PauseDelay:              durationpb.New(time.Hour),
		PausedSessionRetention:  &pb.PausedSessionRetention{Retention: &pb.PausedSessionRetention_Unlimited{Unlimited: true}},
	}, "allowed_runner_profile_ids", "pause_delay", "paused_session_retention")
	added := call(t, manager.AllowRunnerProfile, req(strings.ToUpper(assistant))).Settings
	if !slices.Equal(added.AllowedRunnerProfileIds, []string{p, q, assistant}) ||
		!proto.Equal(added.PauseDelay, saved.PauseDelay) || !proto.Equal(added.PausedSessionRetention, saved.PausedSessionRetention) ||
		!proto.Equal(added, get()) {
		t.Fatalf("profile add changed other settings: %v", added)
	}
	fails(t, connect.CodePermissionDenied, member.AllowRunnerProfile, req(assistant))
	fails(t, connect.CodeInvalidArgument, manager.AllowRunnerProfile, req("invalid"))
	fails(t, connect.CodeInvalidArgument, manager.AllowRunnerProfile, req(dbtest.ID(t)))
	fails(t, connect.CodeInvalidArgument, manager.AllowRunnerProfile, req(ineligible))
	if !proto.Equal(added, get()) {
		t.Fatal("a rejected add changed the settings")
	}

	full := append([]string(nil), added.AllowedRunnerProfileIds...)
	for len(full) < 1000 {
		full = append(full, dbtest.ID(t))
	}
	e.exec("UPDATE organization_settings SET allowed_runner_profile_ids=$2::text[]::uuid[] WHERE organization_id=$1", e.org, full)
	before := get()
	fails(t, connect.CodeInvalidArgument, manager.AllowRunnerProfile, req(removed))
	upstreamCalls := len(e.fake.Calls("ListDevSessionProfiles"))
	e.fake.SetProfiles(e.org)
	if got := call(t, manager.AllowRunnerProfile, req(assistant)).Settings; !proto.Equal(before, got) || !proto.Equal(before, get()) {
		t.Fatal("a repeated add changed the full list or its update time")
	}
	if len(e.fake.Calls("ListDevSessionProfiles")) != upstreamCalls {
		t.Fatal("a repeated add consulted SandRun")
	}
}

func TestAllowRunnerProfileConcurrentFirstWrites(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	first, second := dbtest.ID(t), dbtest.ID(t)
	add := overlapProfileAdds(t, e, first, second, first)
	add()
	v := call(t, e.as(alice).orgs.GetOrganizationSettings, &pb.GetOrganizationSettingsRequest{OrganizationId: e.org}).Settings
	want := []string{first, second}
	slices.Sort(want)
	if !slices.Equal(slices.Sorted(slices.Values(v.AllowedRunnerProfileIds)), want) ||
		v.PauseDelay.AsDuration() != 10*time.Minute || v.PausedSessionRetention.GetDuration().AsDuration() != 30*24*time.Hour {
		t.Fatal(v)
	}
}

func TestAllowRunnerProfileConcurrentExistingSettings(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.settings(&pb.OrganizationSettings{AllowedRunnerProfileIds: []string{e.profile}}, "allowed_runner_profile_ids")
	concurrent := dbtest.ID(t)
	ids := []string{dbtest.ID(t), dbtest.ID(t)}
	// Leave room in the app's pool to observe all three blocked requests,
	// even when the pool has its minimum of four default connections.
	admin, err := pgx.ConnectConfig(t.Context(), e.db.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(context.Background()) }()
	tx, err := admin.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	// Keep the previous list visible while the add requests begin. A request
	// that skips the row lock can read that list and then block on its write.
	if _, err := tx.Exec(t.Context(), `UPDATE organization_settings SET allowed_runner_profile_ids=ARRAY[$2::uuid,$3::uuid]
 WHERE organization_id=$1`, e.org, e.profile, concurrent); err != nil {
		t.Fatal(err)
	}
	finish := overlapProfileAdds(t, e, ids...)
	manager := e.as(bob).orgs
	const pause = 42 * time.Minute
	update := make(chan error, 1)
	go func() {
		_, err := manager.UpdateOrganizationSettings(t.Context(), connect.NewRequest(&pb.UpdateOrganizationSettingsRequest{
			OrganizationId: e.org,
			Settings:       &pb.OrganizationSettings{PauseDelay: durationpb.New(pause)},
			UpdateMask:     mask("pause_delay"),
		}))
		update <- err
	}()
	e.eventually("the settings writers are blocked by the settings transaction", func() bool {
		return scalar[int](e, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database()
 AND wait_event_type='Lock' AND (query LIKE '%organization_settings%' OR query LIKE 'INSERT INTO directory_activations%')`) == len(ids)+1
	})
	if got := scalar[int](e, `SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a USING(pid)
 WHERE a.datname=current_database() AND a.wait_event_type='Lock' AND l.relation='organization_settings'::regclass
 AND l.mode='RowExclusiveLock' AND l.granted`); got != len(ids)+1 {
		t.Fatalf("%d blocked writers already hold the table write lock, want %d", got, len(ids)+1)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	finish()
	if err := <-update; err != nil {
		t.Fatal(err)
	}
	v := call(t, e.as(alice).orgs.GetOrganizationSettings, &pb.GetOrganizationSettingsRequest{OrganizationId: e.org}).Settings
	want := append(ids, e.profile, concurrent)
	slices.Sort(want)
	if !slices.Equal(slices.Sorted(slices.Values(v.AllowedRunnerProfileIds)), want) {
		t.Fatalf("stored profiles %v, want %v", v.AllowedRunnerProfileIds, want)
	}
	if v.PauseDelay.AsDuration() != pause {
		t.Fatalf("pause delay %v, want %v", v.PauseDelay.AsDuration(), pause)
	}
}

// overlapProfileAdds releases the requests only after all SandRun lookups have
// started. The returned function waits for the released requests to finish.
func overlapProfileAdds(t *testing.T, e *env, ids ...string) func() {
	t.Helper()
	profiles := make([]*sandrunv1.DevSessionProfile, 0, len(ids))
	for _, id := range slices.Compact(slices.Sorted(slices.Values(ids))) {
		profiles = append(profiles, sandrunfake.Profile(id))
	}
	e.fake.SetProfiles(e.org, profiles...)
	entered, release := make(chan struct{}, len(ids)), make(chan struct{})
	e.fake.Before("ListDevSessionProfiles", func(ctx context.Context, _ sandrunfake.Call) error {
		entered <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	results := make(chan error, len(ids))
	manager := e.as(alice).orgs
	for _, id := range ids {
		go func() {
			res, err := manager.AllowRunnerProfile(ctx, connect.NewRequest(&pb.AllowRunnerProfileRequest{OrganizationId: e.org, RunnerProfileId: id}))
			if err == nil && !slices.Contains(res.Msg.Settings.AllowedRunnerProfileIds, id) {
				err = fmt.Errorf("profile %s is missing from the response", id)
			}
			results <- err
		}()
	}
	for range ids {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("profile lookups did not overlap:", ctx.Err())
		}
	}
	close(release)
	return func() {
		t.Helper()
		for range ids {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestAllowList(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ids := []string{dbtest.ID(t), dbtest.ID(t), dbtest.ID(t), dbtest.ID(t)}
	missing, other, limited, windows := ids[0], ids[1], ids[2], ids[3]
	l, w := sandrunfake.Profile(limited), sandrunfake.Profile(windows)
	l.MaxTtl = durationpb.New(time.Hour)
	w.GuestOs = sandrunv1.GuestOs_GUEST_OS_WINDOWS
	all := []*sandrunv1.DevSessionProfile{sandrunfake.Profile(missing), sandrunfake.Profile(other), l, w}
	e.fake.SetProfiles(e.org, all...)
	set := func(ids ...string) []string {
		t.Helper()
		return e.settings(&pb.OrganizationSettings{AllowedRunnerProfileIds: ids}, "allowed_runner_profile_ids").AllowedRunnerProfileIds
	}
	reject := func(ids ...string) {
		t.Helper()
		before := call(t, e.as(bob).orgs.GetOrganizationSettings, &pb.GetOrganizationSettingsRequest{OrganizationId: e.org}).Settings.AllowedRunnerProfileIds
		fails(t, connect.CodeInvalidArgument, e.as(alice).orgs.UpdateOrganizationSettings, &pb.UpdateOrganizationSettingsRequest{OrganizationId: e.org,
			Settings: &pb.OrganizationSettings{AllowedRunnerProfileIds: ids}, UpdateMask: mask("allowed_runner_profile_ids")})
		if after := call(t, e.as(bob).orgs.GetOrganizationSettings, &pb.GetOrganizationSettingsRequest{OrganizationId: e.org}).Settings.AllowedRunnerProfileIds; !slices.Equal(before, after) {
			t.Fatal(before, after)
		}
	}
	reject(dbtest.ID(t))
	reject(limited)
	reject(windows)
	if got := set(missing, missing); !slices.Equal(got, []string{missing}) {
		t.Fatal(got)
	}
	var profiles []*pb.RunnerProfile
	for token := ""; ; {
		res := call(t, e.as(carol).orgs.ListRunnerProfiles, &pb.ListRunnerProfilesRequest{OrganizationId: e.org, PageToken: token})
		profiles = append(profiles, res.Profiles...)
		if token = res.NextPageToken; token == "" {
			break
		}
	}
	if len(profiles) != 4 || !profiles[0].Allowed || !profiles[0].Selectable || profiles[1].Allowed || profiles[2].Selectable || profiles[3].Selectable ||
		!slices.Equal(profiles[2].Ineligibility, []pb.ProfileIneligibility{pb.ProfileIneligibility_PROFILE_INELIGIBILITY_HAS_MAXIMUM_LIFETIME}) ||
		!slices.Equal(profiles[3].Ineligibility, []pb.ProfileIneligibility{pb.ProfileIneligibility_PROFILE_INELIGIBILITY_GUEST_OS_UNSUPPORTED}) {
		t.Fatal(profiles)
	}
	// SandRun no longer returns the first profile.
	e.fake.SetProfiles(e.org, all[1:]...)
	if got := set(missing, other); !slices.Equal(got, []string{missing, other}) {
		t.Fatal(got)
	}
	reject(missing, other, dbtest.ID(t))
	if got := set(other); !slices.Equal(got, []string{other}) {
		t.Fatal(got)
	}
	reject(missing, other)
	// A stored profile that still exists but is not selectable any more is
	// checked like a new one.
	changed := sandrunfake.Profile(other)
	changed.MaxTtl = durationpb.New(time.Hour)
	e.fake.SetProfiles(e.org, changed)
	reject(other)
	set()
}

func TestAllowListDistinctLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const limit = 1000
	const path = "allowed_runner_profile_ids"
	ids := make([]string, 0, limit)
	submitted := make([]string, 0, 2*limit)
	profiles := make([]*sandrunv1.DevSessionProfile, 0, limit)
	for range limit {
		id := dbtest.ID(t)
		ids = append(ids, id)
		submitted = append(submitted, strings.ToUpper(id), id)
		profiles = append(profiles, sandrunfake.Profile(id))
	}
	e.fake.SetProfiles(e.org, profiles...)
	// The order of SandRun's list is independent of the stored settings order.
	slices.Reverse(ids)
	slices.Reverse(submitted)
	saved := e.settings(&pb.OrganizationSettings{AllowedRunnerProfileIds: submitted}, path, path)
	if !slices.Equal(saved.AllowedRunnerProfileIds, ids) {
		t.Fatal("update did not retain the canonical IDs in first appearance order")
	}
	records := e.logs.records("organization_settings_updated")
	if len(records) != 1 {
		t.Fatalf("got %d settings updates, want 1", len(records))
	}
	paths, _ := records[0]["paths"].([]any)
	if len(paths) != 1 || paths[0] != path {
		t.Fatalf("logged paths %v, want [%s]", paths, path)
	}
	get := &pb.GetOrganizationSettingsRequest{OrganizationId: e.org}
	client := e.as(alice).orgs
	if stored := call(t, client.GetOrganizationSettings, get).Settings; !slices.Equal(stored.AllowedRunnerProfileIds, ids) {
		t.Fatal("stored canonical IDs differ from the update")
	}

	before := len(e.fake.Calls("ListDevSessionProfiles"))
	for _, tc := range []struct {
		ids  []string
		want string
	}{
		{append(slices.Clone(ids), dbtest.ID(t), "invalid"), "must have at most 1000 entries"},
		{append(slices.Clone(ids), "invalid"), "must be a UUID v7"},
	} {
		req := &pb.UpdateOrganizationSettingsRequest{OrganizationId: e.org, UpdateMask: mask(path),
			Settings: &pb.OrganizationSettings{AllowedRunnerProfileIds: tc.ids}}
		if got := fails(t, connect.CodeInvalidArgument, client.UpdateOrganizationSettings, req); got != "invalid_argument: invalid "+path+": "+tc.want {
			t.Fatalf("got %q, want %q", got, tc.want)
		}
	}
	if calls := len(e.fake.Calls("ListDevSessionProfiles")) - before; calls != 0 {
		t.Fatalf("rejected updates made %d profile lookups", calls)
	}
	if stored := call(t, client.GetOrganizationSettings, get).Settings; !slices.Equal(stored.AllowedRunnerProfileIds, ids) || !stored.UpdateTime.AsTime().Equal(saved.UpdateTime.AsTime()) {
		t.Fatal("rejected updates changed the stored settings")
	}
}

func TestCredentials(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	set := func(scope pb.CredentialScope, vendor pb.AgentVendor, kind pb.VendorCredentialKind, value string) *pb.SetVendorCredentialRequest {
		return &pb.SetVendorCredentialRequest{OrganizationId: e.org, Scope: scope, Vendor: vendor, Kind: kind, Value: []byte(value)}
	}
	fails(t, connect.CodePermissionDenied, e.as(carol).creds.SetVendorCredential, set(1, claude, 1, "k"))
	object := `{"a":"` + strings.Repeat("x", 64<<10-8) + `"}`
	for _, bad := range []*pb.SetVendorCredentialRequest{
		set(0, claude, 1, "k"), set(2, 0, 1, "k"), set(2, claude, 0, "k"), set(2, claude, 3, "{}"), set(2, codex, 2, "k"), set(2, claude, 1, ""),
		set(2, claude, 1, "a\x00b"), set(2, claude, 1, "k\n"), set(2, codex, 3, "[]"), set(2, codex, 3, "{"), set(2, codex, 3, object+" "), set(2, 9, 1, "k"),
	} {
		fails(t, connect.CodeInvalidArgument, e.as(alice).creds.SetVendorCredential, bad)
	}
	call(t, e.as(alice).creds.SetVendorCredential, set(2, codex, 3, object))
	shared := call(t, e.as(bob).creds.SetVendorCredential, set(1, claude, 1, "k1")).Credential
	own := call(t, e.as(carol).creds.SetVendorCredential, set(2, claude, 1, "k2")).Credential
	next := call(t, e.as(carol).creds.SetVendorCredential, set(2, claude, 2, "k3")).Credential
	if own.OwnerUserId != carol || next.VendorCredentialId != own.VendorCredentialId || next.Kind != 2 || next.UpdatedBy != pb.CredentialUpdateSource_CREDENTIAL_UPDATE_SOURCE_USER || !next.ValueSetAt.AsTime().After(own.ValueSetAt.AsTime()) {
		t.Fatal(own, next)
	}
	if g := scalar[int](e, "SELECT user_generation FROM vendor_credentials WHERE vendor_credential_id=$1", own.VendorCredentialId); g != 2 {
		t.Fatal(g)
	}
	var seen []string
	for token := ""; ; {
		res := call(t, e.as(carol).creds.ListVendorCredentials, &pb.ListVendorCredentialsRequest{OrganizationId: e.org, PageSize: 1, PageToken: token})
		for _, c := range res.Credentials {
			seen = append(seen, c.VendorCredentialId)
		}
		if token = res.NextPageToken; token == "" {
			break
		}
	}
	if !slices.Equal(seen, []string{shared.VendorCredentialId, own.VendorCredentialId}) {
		t.Fatal(seen)
	}
	remove := func(id string) *pb.DeleteVendorCredentialRequest {
		return &pb.DeleteVendorCredentialRequest{OrganizationId: e.org, VendorCredentialId: id}
	}
	fails(t, connect.CodePermissionDenied, e.as(carol).creds.DeleteVendorCredential, remove(shared.VendorCredentialId))
	fails(t, connect.CodeNotFound, e.as(alice).creds.DeleteVendorCredential, remove(own.VendorCredentialId))
	call(t, e.as(alice).creds.DeleteVendorCredential, remove(shared.VendorCredentialId))
	call(t, e.as(carol).creds.DeleteVendorCredential, remove(own.VendorCredentialId))
	fails(t, connect.CodeNotFound, e.as(carol).creds.DeleteVendorCredential, remove(own.VendorCredentialId))
	if n := scalar[int](e, "SELECT count(*) FROM vendor_credentials WHERE position('xxxxxxxxxxxxxxxx'::bytea IN ciphertext)>0"); n != 0 {
		t.Fatal("plain text")
	}
}

func TestSecrets(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.as(carol).creds
	set := func(name, value string) *pb.SetSessionSecretRequest {
		return &pb.SetSessionSecretRequest{OrganizationId: e.org, Name: name, Value: value}
	}
	for _, name := range []string{"", "1A", "A-B", strings.Repeat("A", 129), "SANDCREW_X", "sandcrew_x", "ANTHROPIC_API_KEY", "Codex_Home", "IS_SANDBOX", "A\n"} {
		fails(t, connect.CodeInvalidArgument, c.SetSessionSecret, set(name, "v"))
	}
	fails(t, connect.CodeInvalidArgument, c.SetSessionSecret, set("A", strings.Repeat("v", 32<<10+1)))
	fails(t, connect.CodeInvalidArgument, c.SetSessionSecret, set("A", "a\x00b"))
	first := call(t, c.SetSessionSecret, set("A", strings.Repeat("v", 32<<10))).Secret
	if again := call(t, c.SetSessionSecret, set("A", "")).Secret; again.SessionSecretId != first.SessionSecretId {
		t.Fatal(again)
	}
	// An add never replaces the stored value of an existing name.
	add := func(name string) *pb.SetSessionSecretRequest {
		r := set(name, "other")
		r.WriteMode = pb.SessionSecretWriteMode_SESSION_SECRET_WRITE_MODE_CREATE
		return r
	}
	stored := func() string {
		return scalar[string](e, "SELECT encode(ciphertext,'hex')||' '||value_set_at FROM session_secrets WHERE session_secret_id=$1", first.SessionSecretId)
	}
	before := stored()
	fails(t, connect.CodeAlreadyExists, c.SetSessionSecret, add("A"))
	if stored() != before {
		t.Fatal("an add changed an existing secret")
	}
	// Names are case-sensitive and scoped to the user.
	lower := call(t, c.SetSessionSecret, add("a")).Secret
	call(t, c.DeleteSessionSecret, &pb.DeleteSessionSecretRequest{OrganizationId: e.org, SessionSecretId: lower.SessionSecretId})
	other := call(t, e.as(alice).creds.SetSessionSecret, add("A")).Secret
	call(t, e.as(alice).creds.DeleteSessionSecret, &pb.DeleteSessionSecretRequest{OrganizationId: e.org, SessionSecretId: other.SessionSecretId})
	unknown := set("A", "v")
	unknown.WriteMode = 99
	fails(t, connect.CodeInvalidArgument, c.SetSessionSecret, unknown)
	e.exec(`INSERT INTO session_secrets(session_secret_id,organization_id,owner_user_id,name,ciphertext,key_id)
 SELECT gen_random_uuid(),$1,$2,'S'||n,'x','k1' FROM generate_series(1,99) n`, e.org, carol)
	fails(t, connect.CodeResourceExhausted, c.SetSessionSecret, set("B", "v"))
	call(t, c.SetSessionSecret, set("A", "v"))
	if list := call(t, e.as(alice).creds.ListSessionSecrets, &pb.ListSessionSecretsRequest{OrganizationId: e.org}).Secrets; len(list) != 0 {
		t.Fatal(list)
	}
	fails(t, connect.CodeNotFound, e.as(alice).creds.DeleteSessionSecret, &pb.DeleteSessionSecretRequest{OrganizationId: e.org, SessionSecretId: first.SessionSecretId})
	call(t, c.DeleteSessionSecret, &pb.DeleteSessionSecretRequest{OrganizationId: e.org, SessionSecretId: first.SessionSecretId})
}

func TestKeyRotation(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(e *env) { e.options.Intervals.Startup = 20 * time.Millisecond })
	call(t, e.as(carol).creds.SetSessionSecret, &pb.SetSessionSecretRequest{OrganizationId: e.org, Name: "A", Value: "v"})
	old := scalar[[]byte](e, "SELECT ciphertext FROM session_secrets")
	e.stop()
	e.exec("UPDATE session_secrets SET key_id=key_id") // no change without a new key
	keys, err := parseKeys("k2:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBA=," + keyText)
	if err != nil {
		t.Fatal(err)
	}
	e.config.Keys = keys
	e.start()
	e.eventually("the re-encryption", func() bool { return scalar[string](e, "SELECT key_id FROM session_secrets") == "k2" })
	if bytes.Equal(old, scalar[[]byte](e, "SELECT ciphertext FROM session_secrets")) {
		t.Fatal("ciphertext")
	}
}

func TestListSessions(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	e.fake.Auto(false, true, true)
	var ids []string
	for i := range 5 {
		user := alice
		if i%2 == 1 {
			user = carol
		}
		ids = append(ids, e.create(user, "hi", func(r *pb.CreateSessionRequest) { r.Label = fmt.Sprint(i) }).SessionId)
	}
	slices.Reverse(ids)
	list := func(user string, change func(*pb.ListSessionsRequest)) (out []string) {
		t.Helper()
		req := &pb.ListSessionsRequest{OrganizationId: e.org, PageSize: 2}
		change(req)
		for {
			res := call(t, e.as(user).ListSessions, req)
			for _, s := range res.Sessions {
				out = append(out, s.SessionId)
			}
			if req.PageToken = res.NextPageToken; req.PageToken == "" {
				return out
			}
		}
	}
	if got := list(carol, func(*pb.ListSessionsRequest) {}); !slices.Equal(got, ids) {
		t.Fatal(got, ids)
	}
	if got := list(carol, func(r *pb.ListSessionsRequest) { r.Owner = &pb.ListSessionsRequest_OwnedByCaller{OwnedByCaller: true} }); !slices.Equal(got, []string{ids[1], ids[3]}) {
		t.Fatal(got)
	}
	if got := list(carol, func(r *pb.ListSessionsRequest) { r.Owner = &pb.ListSessionsRequest_OwnerUserId{OwnerUserId: alice} }); len(got) != 3 {
		t.Fatal(got)
	}
	if got := list(carol, func(r *pb.ListSessionsRequest) {
		r.States = []pb.SessionState{ended, queued}
		r.Vendors = []pb.AgentVendor{claude}
	}); len(got) != 5 {
		t.Fatal(got)
	}
	if got := list(carol, func(r *pb.ListSessionsRequest) { r.Vendors = []pb.AgentVendor{codex} }); len(got) != 0 {
		t.Fatal(got)
	}
	for _, bad := range []*pb.ListSessionsRequest{{States: []pb.SessionState{99}}, {Vendors: []pb.AgentVendor{99}}, {PageSize: -1}, {PageToken: "%"}, {PageToken: "e30"}} {
		bad.OrganizationId = e.org
		fails(t, connect.CodeInvalidArgument, e.as(carol).ListSessions, bad)
	}
}

func TestInputLimits(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	c := e.as(carol)
	for range 10 {
		fails(t, connect.CodeInvalidArgument, c.CreateSession, e.creation(""))
	}
	fails(t, connect.CodeResourceExhausted, c.CreateSession, e.creation(""))
	// A user who is no member cannot use up the limit of the organization.
	for range 12 {
		fails(t, connect.CodeNotFound, e.as(dave).CreateSession, e.creation(""))
	}
}

func TestUnboundPrivateDataCannotBeAdopted(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.exec(`INSERT INTO session_secrets(session_secret_id,organization_id,owner_user_id,name,ciphertext,key_id)
 VALUES (gen_random_uuid(),$1,$2,'PRIVATE','x','k1')`, e.org, carol)
	fails(t, connect.CodeNotFound, e.as(carol).creds.ListSessionSecrets, &pb.ListSessionSecretsRequest{OrganizationId: e.org})
	if e.count("session_secrets") != 1 || e.count("directory_members") != 0 {
		t.Fatal("an unbound record was deleted or adopted")
	}
}
