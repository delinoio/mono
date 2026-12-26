// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestAgentVersionPolicyConcurrentWriteTime(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		seededPolicy bool
	}{
		{name: "first_insert"},
		{name: "existing_policy", seededPolicy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			org := env.NewOrg("alice")
			ctx, cancel := context.WithTimeout(t.Context(), 2*fixtureLockTimeout)
			defer cancel()
			const (
				follow = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_FOLLOW_DEFAULT
				hold   = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD
				pin    = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_PIN
			)
			if tc.seededPolicy {
				if _, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{
					OrganizationId: org.ID, Mode: follow,
				})); err != nil {
					t.Fatalf("seed policy: %v", err)
				}
			}
			const policyTable = "agent_version_policies"
			before := orgRecordCounts(t, env, org.ID, policyTable)
			gate := holdFixtureLock(t, env.DB.Pool, "LOCK TABLE agent_releases IN ACCESS EXCLUSIVE MODE")
			type updateResult struct {
				policy *ownsandv1.AgentVersionPolicy
				err    error
			}
			first := startFixtureLockWorker(t, "owner policy update", func(ctx context.Context) updateResult {
				response, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{
					OrganizationId: org.ID, Mode: pin, PinnedVersion: "1.2.3",
				}))
				if err != nil {
					return updateResult{err: err}
				}
				return updateResult{policy: response.Msg.GetPolicy()}
			})
			waitForBlockedFixtureQuery(t, env, "SELECT EXISTS (SELECT 1 FROM agent_releases%", gate.Conn().PgConn().PID())

			// HOLD skips the release lookup, so the admin can commit while
			// the owner's PIN request still waits before its write.
			env.Clock.Advance(time.Minute)
			adminTime := env.Clock.Now()
			admin, err := env.User(org.Admin).Device.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{
				OrganizationId: org.ID, Mode: hold,
			}))
			if err != nil {
				t.Fatalf("admin policy update: %v", err)
			}
			assertPolicyWrite(t, admin.Msg.GetPolicy(), org.ID, hold, "", org.Admin, adminTime)

			// A wall clock correction can give the later writer an older sample.
			env.Clock.StepWall(-time.Second)
			finishFixtureLock(t, "release agent release lookup", gate.Commit)
			owner := <-first
			if owner.err != nil {
				t.Fatalf("owner policy update: %v", owner.err)
			}
			assertPolicyWrite(t, owner.policy, org.ID, pin, "1.2.3", org.Owner, adminTime)
			read, err := org.OwnerClient.Device.GetAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.GetAgentVersionPolicyRequest{OrganizationId: org.ID}))
			if err != nil {
				t.Fatalf("get agent version policy: %v", err)
			}
			if got := read.Msg.GetPolicy(); !proto.Equal(got, owner.policy) {
				t.Fatalf("Get policy = %v, want owner's committed policy %v", got, owner.policy)
			}
			if got, want := orgRecordCounts(t, env, org.ID, policyTable), ([3]int{1, before[1] + 2, before[2] + 2}); got != want {
				t.Fatalf("policy, audit and control rows = %v, want %v", got, want)
			}
		})
	}
}

func TestAgentVersionPolicySamplesTimeAfterWriteLock(t *testing.T) {
	t.Parallel()
	// The simple protocol sends the organization ID inline, so a waiter in
	// pg_stat_activity shows the quoted ID and not the $1 placeholder.
	for _, mode := range []pgx.QueryExecMode{pgx.QueryExecModeCacheStatement, pgx.QueryExecModeSimpleProtocol} {
		t.Run(mode.String(), func(t *testing.T) {
			env := testenv.New(t, func(o *app.Options) {
				cfg := o.DB.Pool.Config()
				cfg.ConnConfig.DefaultQueryExecMode = mode
				pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(pool.Close)
				o.DB = &db.DB{Pool: pool}
			})
			org := env.NewOrg("alice")
			const policyWriteLock = "SELECT pg_advisory_xact_lock(hashtextextended('ownsand.agent-version-policy:' || $1::text, 0))"
			// The waiter pattern ends before the organization ID, which has a
			// different text under each protocol.
			const policyWriteLockWaiter = "SELECT pg_advisory_xact_lock(hashtextextended('ownsand.agent-version-policy:' || %"
			gate := holdFixtureLock(t, env.DB.Pool, policyWriteLock, org.ID)
			const hold = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD
			update := startFixtureLockWorker(t, "first policy insert", func(ctx context.Context) error {
				_, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{
					OrganizationId: org.ID, Mode: hold,
				}))
				return err
			})
			waitForBlockedFixtureQuery(t, env, policyWriteLockWaiter, gate.Conn().PgConn().PID())
			env.Clock.Advance(time.Minute)
			wantTime := env.Clock.Now()
			finishFixtureLock(t, "release policy writer", gate.Commit)
			if err := <-update; err != nil {
				t.Fatalf("first policy insert: %v", err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
			defer cancel()
			read, err := org.OwnerClient.Device.GetAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.GetAgentVersionPolicyRequest{OrganizationId: org.ID}))
			if err != nil {
				t.Fatalf("get first stored policy: %v", err)
			}
			assertPolicyWrite(t, read.Msg.GetPolicy(), org.ID, hold, "", org.Owner, wantTime)
		})
	}
}

func assertPolicyWrite(t *testing.T, policy *ownsandv1.AgentVersionPolicy, orgID string, mode ownsandv1.AgentVersionPolicyMode, pinned, user string, updateTime time.Time) {
	t.Helper()
	if policy.GetOrganizationId() != orgID || policy.GetMode() != mode || policy.GetPinnedVersion() != pinned ||
		policy.GetUpdatedBy().GetKind() != ownsandv1.PrincipalKind_PRINCIPAL_KIND_USER || policy.GetUpdatedBy().GetId() != user {
		t.Fatalf("policy = %v, want organization %s, mode %v, pin %q and user %s", policy, orgID, mode, pinned, user)
	}
	if actualTime := policy.GetUpdateTime(); actualTime == nil || !actualTime.AsTime().Equal(updateTime) {
		t.Fatalf("policy update_time = %v, want %s", actualTime, updateTime.Format(time.RFC3339Nano))
	}
}

// update_time does not move back, so two policies can share it. The revision
// orders them for a client.
func TestAgentVersionPolicyRevisionOrdersWrites(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	get := func() *ownsandv1.AgentVersionPolicy {
		t.Helper()
		res, err := org.OwnerClient.Device.GetAgentVersionPolicy(t.Context(), connect.NewRequest(&ownsandv1.GetAgentVersionPolicyRequest{OrganizationId: org.ID}))
		if err != nil {
			t.Fatalf("get agent version policy: %v", err)
		}
		return res.Msg.GetPolicy()
	}
	update := func(mode ownsandv1.AgentVersionPolicyMode) *ownsandv1.AgentVersionPolicy {
		t.Helper()
		res, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(t.Context(), connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{
			OrganizationId: org.ID, Mode: mode,
		}))
		if err != nil {
			t.Fatalf("update agent version policy: %v", err)
		}
		return res.Msg.GetPolicy()
	}

	if got := get(); got.Revision == nil || got.GetRevision() != 0 {
		t.Fatalf("default policy revision = %v, want present 0", got.Revision)
	}
	first := update(ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD)
	env.Clock.StepWall(-time.Second)
	second := update(ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_FOLLOW_DEFAULT)
	if !second.GetUpdateTime().AsTime().Equal(first.GetUpdateTime().AsTime()) {
		t.Fatalf("update_time = %v, want the retained %v", second.GetUpdateTime(), first.GetUpdateTime())
	}
	if first.GetRevision() != 1 || second.GetRevision() != 2 {
		t.Fatalf("revisions = %d, %d, want 1, 2", first.GetRevision(), second.GetRevision())
	}
	if got := get(); !proto.Equal(got, second) {
		t.Fatalf("Get policy = %v, want %v", got, second)
	}
}
