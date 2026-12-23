// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// TestRunnerProfileTimesAreStableAcrossRPCs writes a runner profile while the
// clock has a sub-microsecond remainder. PostgreSQL stores timestamptz at
// microsecond precision, so the create and update responses must report the
// stored times that Get and List return. The expected instants come from the
// fixture clock, not from a response, so a value that all responses share but
// that is wrong still fails.
func TestRunnerProfileTimesAreStableAcrossRPCs(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	admin := w.env.User(w.org.Admin)

	// 123ns and 457ns are below the microsecond precision of the column.
	w.env.Clock.Advance(123 * time.Nanosecond)
	createdAt := w.env.Clock.Now().UTC().Truncate(time.Microsecond)

	checkTimes := func(rpc string, p *sandrunv1.RunnerProfile, wantCreate, wantUpdate time.Time) {
		t.Helper()
		for field, c := range map[string]struct {
			got  *timestamppb.Timestamp
			want time.Time
		}{"create_time": {p.GetCreateTime(), wantCreate}, "update_time": {p.GetUpdateTime(), wantUpdate}} {
			// AsTime maps a nil timestamp to the Unix epoch, so check presence first.
			if c.got == nil {
				t.Errorf("%s %s is not set, want %s", rpc, field, c.want.Format(time.RFC3339Nano))
				continue
			}
			if !c.got.AsTime().Equal(c.want) {
				t.Errorf("%s %s = %s, want %s", rpc, field, c.got.AsTime().Format(time.RFC3339Nano), c.want.Format(time.RFC3339Nano))
			}
		}
	}
	readBack := func(id string, wantCreate, wantUpdate time.Time) {
		t.Helper()
		got, err := admin.Profile.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: w.org.ID, RunnerProfileId: id}))
		if err != nil {
			t.Fatal(err)
		}
		checkTimes("GetRunnerProfile", got.Msg.GetProfile(), wantCreate, wantUpdate)
		listed, err := admin.Profile.ListRunnerProfiles(ctx, connect.NewRequest(&sandrunv1.ListRunnerProfilesRequest{OrganizationId: w.org.ID}))
		if err != nil {
			t.Fatal(err)
		}
		if len(listed.Msg.GetProfiles()) != 1 {
			t.Fatalf("listed %d runner profiles, want 1", len(listed.Msg.GetProfiles()))
		}
		checkTimes("ListRunnerProfiles", listed.Msg.GetProfiles()[0], wantCreate, wantUpdate)
	}

	created, err := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: linuxDevProfile()}))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetProfile().GetRunnerProfileId()
	checkTimes("CreateRunnerProfile", created.Msg.GetProfile(), createdAt, createdAt)
	readBack(id, createdAt, createdAt)

	w.env.Clock.Advance(time.Second + 334*time.Nanosecond)
	updatedAt := w.env.Clock.Now().UTC().Truncate(time.Microsecond)
	updated, err := admin.Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: id, Profile: &sandrunv1.RunnerProfile{WarmCount: 1},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"warm_count"}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := updated.Msg.GetProfile().GetWarmCount(); got != 1 {
		t.Fatalf("UpdateRunnerProfile warm_count = %d, want 1", got)
	}
	checkTimes("UpdateRunnerProfile", updated.Msg.GetProfile(), createdAt, updatedAt)
	readBack(id, createdAt, updatedAt)
}
