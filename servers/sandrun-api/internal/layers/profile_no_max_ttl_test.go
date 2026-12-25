// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
)

// TestDevSessionWithoutMaxTTL covers DEV_SESSION profiles without a maximum
// lifetime from the profile RPCs to the OwnSand create request.
func TestDevSessionWithoutMaxTTL(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	ctx := t.Context()
	admin := w.env.User(w.org.Admin)
	const week = 7 * 24 * time.Hour
	create := func(p *sandrunv1.RunnerProfile) (*sandrunv1.RunnerProfile, error) {
		resp, err := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: p}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetProfile(), nil
	}
	update := func(id string, p *sandrunv1.RunnerProfile, paths ...string) (*sandrunv1.RunnerProfile, error) {
		resp, err := admin.Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
			OrganizationId: w.org.ID, RunnerProfileId: id, Profile: p, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetProfile(), nil
	}
	unlimited := func(name string, idle time.Duration) *sandrunv1.RunnerProfile {
		p := devProfileProto(name, 0, 0)
		p.IdleTtl, p.MaxTtl = durationpb.New(idle), nil
		return p
	}

	created, err := create(unlimited("unlimited", week))
	if err != nil || created.GetMaxTtl() != nil || created.GetIdleTtl().AsDuration() != week {
		t.Fatalf("created %v (%v)", created, err)
	}
	id := created.GetRunnerProfileId()
	read, err := admin.Profile.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: w.org.ID, RunnerProfileId: id}))
	if err != nil || !proto.Equal(read.Msg.GetProfile(), created) {
		t.Fatalf("read %v (%v), want %v", read, err, created)
	}
	devProfiles := func() map[string]*durationpb.Duration {
		t.Helper()
		list, err := w.env.User(w.org.Member).DevSession.ListDevSessionProfiles(ctx, connect.NewRequest(&sandrunv1.ListDevSessionProfilesRequest{OrganizationId: w.org.ID}))
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]*durationpb.Duration{}
		for _, p := range list.Msg.GetProfiles() {
			out[p.GetName()] = p.GetMaxTtl()
		}
		return out
	}
	w.createProfile(t, devProfileProto("limited", 0, 0))
	if got := devProfiles(); len(got) != 2 || got["unlimited"] != nil || got["limited"].AsDuration() != 4*time.Hour {
		t.Fatalf("dev session profiles %v", got)
	}

	for name, p := range map[string]*sandrunv1.RunnerProfile{
		"idle over 7 days": unlimited("a", week+time.Millisecond),
		"zero idle":        unlimited("b", 0),
		"zero max": func() *sandrunv1.RunnerProfile {
			p := devProfileProto("c", 0, 0)
			p.MaxTtl = durationpb.New(0)
			return p
		}(),
		"idle over max": func() *sandrunv1.RunnerProfile {
			p := devProfileProto("d", 0, 0)
			p.IdleTtl = durationpb.New(5 * time.Hour)
			return p
		}(),
		"GITHUB_JOB without max_ttl": func() *sandrunv1.RunnerProfile {
			p := unlimited("e", time.Hour)
			p.WorkloadKind, p.WorkspacePath = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, ""
			return p
		}(),
		"AGENT_SESSION without max_ttl": func() *sandrunv1.RunnerProfile {
			p := unlimited("f", time.Hour)
			p.WorkloadKind, p.WorkspacePath, p.AgentIntegrationId = sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION, "", api.NewID()
			return p
		}(),
	} {
		_, err := create(p)
		wantCode(t, name, err, connect.CodeInvalidArgument)
	}

	// The sandbox of the session has no maximum lifetime.
	owner := w.env.User(w.org.Member)
	w.waitState(t, w.createSession(t, owner, id).GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	sandboxes := w.fake.Sandboxes(w.osOrg)
	if len(sandboxes) != 1 || sandboxes[0].GetMaxTtl() != nil || sandboxes[0].GetIdleTtl().AsDuration() != week {
		t.Fatalf("sandboxes %v", sandboxes)
	}

	// A mask without max_ttl keeps it absent; a masked value sets it, and a
	// masked max_ttl without a value removes it again.
	got, err := update(id, &sandrunv1.RunnerProfile{WarmCount: 0, IdleTtl: durationpb.New(time.Hour)}, "idle_ttl")
	if err != nil || got.GetMaxTtl() != nil {
		t.Fatalf("unrelated update %v (%v)", got, err)
	}
	got, err = update(id, &sandrunv1.RunnerProfile{MaxTtl: durationpb.New(week)}, "max_ttl")
	if err != nil || got.GetMaxTtl().AsDuration() != week {
		t.Fatalf("set max_ttl %v (%v)", got, err)
	}
	if got := devProfiles()["unlimited"].AsDuration(); got != week {
		t.Fatalf("stored max_ttl %v, want 7 days", got)
	}
	got, err = update(id, &sandrunv1.RunnerProfile{}, "max_ttl")
	if err != nil || got.GetMaxTtl() != nil {
		t.Fatalf("clear max_ttl %v (%v)", got, err)
	}
	_, err = update(id, &sandrunv1.RunnerProfile{MaxTtl: durationpb.New(time.Minute)}, "max_ttl")
	wantCode(t, "max_ttl below idle_ttl", err, connect.CodeInvalidArgument)
	_, err = update(id, &sandrunv1.RunnerProfile{MaxTtl: durationpb.New(0)}, "max_ttl")
	wantCode(t, "masked zero max_ttl", err, connect.CodeInvalidArgument)
	ci := devProfileProto("linux-ci", 0, 0)
	ci.WorkloadKind, ci.WorkspacePath = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, ""
	_, err = update(w.createProfile(t, ci), &sandrunv1.RunnerProfile{}, "max_ttl")
	wantCode(t, "clear max_ttl of a GITHUB_JOB profile", err, connect.CodeInvalidArgument)

	// The previous release reads max_ttl_ms only: it finds a valid lifetime. The
	// value that it writes wins over the mark that it does not know.
	var maxTTL int64
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT max_ttl_ms FROM runner_profiles WHERE runner_profile_id = $1 AND no_max_ttl", id).Scan(&maxTTL); err != nil {
		t.Fatal(err)
	}
	if time.Duration(maxTTL)*time.Millisecond != week {
		t.Fatalf("max_ttl_ms = %d, want the 7-day placeholder", maxTTL)
	}
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE runner_profiles SET max_ttl_ms = $2 WHERE runner_profile_id = $1", id, (2 * time.Hour).Milliseconds()); err != nil {
		t.Fatal(err)
	}
	if got := devProfiles()["unlimited"].AsDuration(); got != 2*time.Hour {
		t.Fatalf("max_ttl after a write of the previous release = %v", got)
	}
}
