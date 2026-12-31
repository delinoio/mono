// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// runnerVisibilityDirectory serves the background worker as well as the RPCs.
type runnerVisibilityDirectory struct{ *delegatedDirectory }

func (runnerVisibilityDirectory) Activate(context.Context, string, string) error { return nil }

func (d runnerVisibilityDirectory) Membership(ctx context.Context, user, org string) (productaccess.Membership, error) {
	grant, err := d.Check(ctx, user, org)
	return productaccess.Membership{ID: grant.MembershipID}, err
}

// The managed link has no API key. The fake uses a fixture key internally.
type runnerVisibilityOwnSand struct{ *ownsandfake.Fake }

func (f runnerVisibilityOwnSand) New(orgID, key string) (ownsandclient.Client, error) {
	if key != "" {
		return nil, fmt.Errorf("expected a managed OwnSand link")
	}
	return f.Fake.New(orgID, ownsandKey('a'))
}

func TestDirectRunnerAuthorizationAfterRequestRetention(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	orgID := api.NewID()
	directory := &delegatedDirectory{
		admin:  productaccess.Grant{OrganizationID: orgID, MembershipID: api.NewID(), Name: "Studio", Created: time.Now(), Role: accounts.ProductRole_PRODUCT_ROLE_ADMIN},
		member: productaccess.Grant{OrganizationID: orgID, MembershipID: api.NewID(), Name: "Studio", Created: time.Now(), Role: accounts.ProductRole_PRODUCT_ROLE_MEMBER},
		direct: true,
	}
	opt, token, _ := delegationTokens(t)
	fake := ownsandfake.New()
	fake.AddOrg(orgID, ownsandKey('a'))
	env := testenv.New(t, testenv.WithLayerOptions(layers.Options{
		OwnSand: runnerVisibilityOwnSand{fake}, WatchQueueTiming: work.WatchQueueTiming{Poll: 50 * time.Millisecond},
	}, &layers.Layers{}), opt, func(options *app.Options) {
		options.Directory = runnerVisibilityDirectory{directory}
		options.SandCrewClientID = serviceID
	})
	admin, delegated := env.User("admin"), env.Bearer(token)
	profile, err := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{
		OrganizationId: orgID, Profile: devProfileProto("runner-visibility", 0, 0),
	}))
	if err != nil {
		t.Fatal(err)
	}
	create := &sandrunv1.CreateDevSessionRequest{OrganizationId: orgID, RunnerProfileId: profile.Msg.GetProfile().GetRunnerProfileId()}
	direct, err := admin.DevSession.CreateDevSession(ctx, connect.NewRequest(create))
	if err != nil {
		t.Fatal(err)
	}
	delegatedSession, err := delegated.DevSession.CreateDevSession(ctx, actingAs("viewer", create))
	if err != nil {
		t.Fatal(err)
	}
	var directRunner, delegatedRunner *sandrunv1.DevSession
	eventuallyCtx(t, "both dev sessions running", func(ctx context.Context) (bool, error) {
		d, err := admin.DevSession.GetDevSession(ctx, connect.NewRequest(&sandrunv1.GetDevSessionRequest{
			OrganizationId: orgID, DevSessionId: direct.Msg.GetDevSession().GetDevSessionId(),
		}))
		if err != nil {
			return false, err
		}
		a, err := delegated.DevSession.GetDevSession(ctx, actingAs("viewer", &sandrunv1.GetDevSessionRequest{
			OrganizationId: orgID, DevSessionId: delegatedSession.Msg.GetDevSession().GetDevSessionId(),
		}))
		if err != nil {
			return false, err
		}
		directRunner, delegatedRunner = d.Msg.GetDevSession(), a.Msg.GetDevSession()
		return directRunner.GetState() == watchRequestOpen && delegatedRunner.GetState() == watchRequestOpen, nil
	})
	env.StopBackground()
	pool := env.DB.Pool
	directID, delegatedID := directRunner.GetRunnerId(), delegatedRunner.GetRunnerId()
	get := func(id string) (*sandrunv1.Runner, error) { return getRunner(ctx, admin.Work, orgID, id) }
	deleteRunner := func(client *testenv.Clients, id string) error {
		_, err := client.Work.DeleteRunner(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerRequest{OrganizationId: orgID, RunnerId: id}))
		return err
	}
	assertNotFound := func(err error, kind string) {
		t.Helper()
		if connect.CodeOf(err) != connect.CodeNotFound || !strings.Contains(err.Error(), kind+" not found") {
			t.Fatalf("got %v, want not_found for %s", err, kind)
		}
	}
	assertNotFound(deleteRunner(admin, delegatedID), "request")
	assertNotFound(deleteRunner(admin, api.NewID()), "runner")
	if err := deleteRunner(env.User("viewer"), directID); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("member DeleteRunner = %v, want permission_denied", err)
	}
	before, err := get(directID)
	if err != nil || before.GetOwnsandSandboxId() == "" {
		t.Fatalf("direct runner before retention = %v, %v", before, err)
	}
	var delegatedSandbox string
	if err := pool.QueryRow(ctx, `SELECT ownsand_sandbox_id::text FROM runners WHERE runner_id = $1`, delegatedID).Scan(&delegatedSandbox); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{directRunner.GetDevSessionId(), delegatedRunner.GetDevSessionId()} {
		if tag, err := pool.Exec(ctx, `DELETE FROM requests WHERE request_id = $1`, id); err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("purge bound request %s: %v, %v", id, tag, err)
		}
	}

	seedRunner := func(requestID any) string {
		t.Helper()
		id := api.NewID()
		if _, err := pool.Exec(ctx, `INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os,
			state, request_id, ownsand_sandbox_id, idempotency_key, create_request, create_time, update_time)
			VALUES ($1, $2, $3, $4, $5, $6, $7, gen_random_uuid(), gen_random_uuid(), '', now(), now())`,
			id, orgID, create.GetRunnerProfileId(), int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION),
			int16(sandrunv1.GuestOs_GUEST_OS_LINUX), int16(watchRunnerOpen), requestID); err != nil {
			t.Fatal(err)
		}
		return id
	}
	unknownID := seedRunner(api.NewID())
	if _, err := get(directID); err != nil {
		t.Fatalf("get direct runner after retention: %v", err)
	}
	for _, id := range []string{delegatedID, unknownID} {
		_, err := get(id)
		assertNotFound(err, "request")
		assertNotFound(deleteRunner(admin, id), "request")
	}
	listed, err := admin.Work.ListRunners(ctx, connect.NewRequest(&sandrunv1.ListRunnersRequest{OrganizationId: orgID}))
	if err != nil || len(listed.Msg.GetRunners()) != 1 || listed.Msg.GetRunners()[0].GetRunnerId() != directID {
		t.Fatalf("listed runners after retention = %v, %v", listed, err)
	}

	watchCtx, cancel := context.WithTimeout(ctx, testenv.FixtureRPCTimeout())
	defer cancel()
	watch := startQueueWatchWith(t, watchCtx, admin.Work, testenv.Org{ID: orgID})
	defer watch.Close()
	if r := nextQueueWatchEvent(t, watch).GetRunner(); r.GetRunnerId() != directID {
		t.Fatalf("watch snapshot runner = %v, want %s", r, directID)
	}
	if nextQueueWatchEvent(t, watch).GetSnapshotComplete() == nil {
		t.Fatalf("watch snapshot included another event: %v", watch.Msg())
	}
	// Give all updates the same transaction. The hidden rows would precede
	// the direct row in the batch if the visibility filter let them through.
	if err := env.DB.InTx(ctx, func(tx pgx.Tx) error {
		for _, id := range []string{delegatedID, unknownID, directID} {
			if _, err := tx.Exec(ctx, `UPDATE runners SET update_time = now() WHERE runner_id = $1`, id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if r := nextQueueWatchEvent(t, watch).GetRunner(); r.GetRunnerId() != directID {
		t.Fatalf("watch update runner = %v, want %s", r, directID)
	}

	if err := deleteRunner(admin, directID); err != nil {
		t.Fatalf("delete direct runner after retention: %v", err)
	}
	deleted, err := get(directID)
	if err != nil || deleted.GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETED || deleted.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER {
		t.Fatalf("deleted direct runner = %v, %v", deleted, err)
	}
	var state, reason int16
	if err := pool.QueryRow(ctx, `SELECT state, end_reason FROM runners WHERE runner_id = $1`, delegatedID).Scan(&state, &reason); err != nil || state != int16(watchRunnerOpen) || reason != 0 {
		t.Fatalf("delegated runner state = %d, end reason = %d, %v", state, reason, err)
	}
	sandboxes := make(map[string]ownsandv1.SandboxState)
	for _, sb := range fake.Sandboxes(orgID) {
		sandboxes[sb.GetSandboxId()] = sb.GetState()
	}
	for id, want := range map[string]ownsandv1.SandboxState{
		before.GetOwnsandSandboxId(): ownsandv1.SandboxState_SANDBOX_STATE_DELETED,
		delegatedSandbox:             ownsandv1.SandboxState_SANDBOX_STATE_RUNNING,
	} {
		if got := sandboxes[id]; got != want {
			t.Fatalf("sandbox %s state = %s, want %s", id, got, want)
		}
	}
	var auditCount, directAuditCount int
	if err := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE target_id = $3)
		FROM audit_events WHERE organization_id = $1 AND action = $2`, orgID,
		int16(sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_DELETED), directID).Scan(&auditCount, &directAuditCount); err != nil || auditCount != 1 || directAuditCount != 1 {
		t.Fatalf("deletion audits = %d, direct runner audits = %d, %v", auditCount, directAuditCount, err)
	}
	unboundID := seedRunner(nil)
	if err := deleteRunner(admin, unboundID); err != nil {
		t.Fatalf("delete unbound runner: %v", err)
	}
	if r, err := get(unboundID); err != nil || r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETED {
		t.Fatalf("unbound runner after deletion = %v, %v", r, err)
	}
}
