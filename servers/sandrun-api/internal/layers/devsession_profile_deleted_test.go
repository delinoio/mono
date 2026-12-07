// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

// TestDevSessionKeepsProfileDetailsAfterProfileDeletion: a dev session that is
// queued without capacity and canceled by the deletion of its runner profile
// never gets a runner, yet GetDevSession and ListDevSessions (with ended
// sessions) still report its profile name, guest OS and workspace path. A
// session from before the stored profile details, whose profile is already
// gone, reports empty values and the same cancellation.
func TestDevSessionKeepsProfileDetailsAfterProfileDeletion(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	ctx := t.Context()
	// One sandbox: the filler session takes it and the sessions of the
	// profile under test wait in the queue.
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = 1 })
	fillerProfile := w.createProfile(t, devProfileProto("filler", 0, 0))
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	member := w.env.User(w.org.Member)
	w.waitState(t, w.createSession(t, member, fillerProfile).GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)

	queued := w.createSession(t, member, profileID)
	legacy := w.createSession(t, member, profileID)
	for _, s := range []*sandrunv1.DevSession{queued, legacy} {
		if s.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED || s.GetRunnerId() != "" {
			t.Fatalf("created session %v, want a queued session without a runner", s)
		}
	}
	// Make `legacy` look like a request that predates the stored details.
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE requests SET dev_profile_name = NULL, dev_guest_os = NULL, dev_workspace_path = NULL WHERE request_id = $1", legacy.GetDevSessionId()); err != nil {
		t.Fatal(err)
	}

	if _, err := w.env.User(w.org.Admin).Profile.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: profileID})); err != nil {
		t.Fatal(err)
	}

	check := func(label string, s *sandrunv1.DevSession, name string, guest sandrunv1.GuestOs, workspace string) {
		t.Helper()
		if s.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED || s.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED || s.GetRunnerId() != "" {
			t.Errorf("%s: state %s, end reason %s, runner %q; want CANCELED, PROFILE_DELETED and no runner", label, s.GetState(), s.GetEndReason(), s.GetRunnerId())
		}
		if s.GetRunnerProfileName() != name || s.GetGuestOs() != guest || s.GetWorkspacePath() != workspace {
			t.Errorf("%s: profile name %q, guest OS %s, workspace %q; want %q, %s, %q", label, s.GetRunnerProfileName(), s.GetGuestOs(), s.GetWorkspacePath(), name, guest, workspace)
		}
	}
	want := map[string]struct {
		name      string
		guest     sandrunv1.GuestOs
		workspace string
	}{
		queued.GetDevSessionId(): {"linux-dev", sandrunv1.GuestOs_GUEST_OS_LINUX, "/home/dev/work"},
		legacy.GetDevSessionId(): {"", sandrunv1.GuestOs_GUEST_OS_UNSPECIFIED, ""},
	}
	for id, e := range want {
		check("get "+id, w.session(t, id), e.name, e.guest, e.workspace)
	}
	list, err := w.env.User(w.org.Member).DevSession.ListDevSessions(ctx, connect.NewRequest(&sandrunv1.ListDevSessionsRequest{
		OrganizationId: w.org.ID, RunnerProfileId: profileID, IncludeEnded: true}))
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Msg.GetDevSessions()) != len(want) {
		t.Fatalf("list returned %d sessions, want %d", len(list.Msg.GetDevSessions()), len(want))
	}
	for _, s := range list.Msg.GetDevSessions() {
		e, ok := want[s.GetDevSessionId()]
		if !ok {
			t.Fatalf("list returned unexpected session %v", s)
		}
		check("list "+s.GetDevSessionId(), s, e.name, e.guest, e.workspace)
	}
}
