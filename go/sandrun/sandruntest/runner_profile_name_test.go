// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestCreateRunnerProfileNameRule(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("names").GetOrganizationId()
	profiles := sandrunv1connect.NewRunnerProfileServiceClient(http.DefaultClient, s.URL)
	create := func(name string) (*sandrunv1.RunnerProfile, error) {
		res, err := profiles.CreateRunnerProfile(t.Context(), listTestRequest(&sandrunv1.CreateRunnerProfileRequest{
			OrganizationId: org,
			Profile: &sandrunv1.RunnerProfile{
				Name: name, WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION,
				GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, WorkspacePath: t.TempDir(),
			},
		}))
		if err != nil {
			return nil, err
		}
		return res.Msg.GetProfile(), nil
	}
	count := func() int {
		res, err := profiles.ListRunnerProfiles(t.Context(), listTestRequest(&sandrunv1.ListRunnerProfilesRequest{OrganizationId: org}))
		if err != nil {
			t.Fatal(err)
		}
		return len(res.Msg.GetProfiles())
	}

	for _, name := range []string{
		"", "Bad Name", "linux dev", "Linux-dev", "linux_dev", "-linux", "linux-", "linux--dev",
		"linux-dev\n", "café", strings.Repeat("a", 41),
	} {
		if _, err := create(name); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("CreateRunnerProfile(%q) code = %v, want invalid_argument (err %v)", name, connect.CodeOf(err), err)
		}
		if got := count(); got != 0 {
			t.Fatalf("profiles after CreateRunnerProfile(%q) = %d, want 0", name, got)
		}
	}

	for _, name := range []string{"linux-dev", "a", "0", strings.Repeat("a", 40)} {
		created, err := create(name)
		if err != nil {
			t.Fatalf("CreateRunnerProfile(%q): %v", name, err)
		}
		if got := created.GetPriority(); got != sandrunv1.Priority_PRIORITY_NORMAL {
			t.Errorf("CreateRunnerProfile(%q) priority = %v, want NORMAL", name, got)
		}
	}
	if got := count(); got != 4 {
		t.Errorf("profiles = %d, want 4", got)
	}

	// Seeding helpers keep accepting any value.
	if got := s.AddDevSessionProfile(org, "Seeded Name", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir()).GetName(); got != "Seeded Name" {
		t.Errorf("seeded name = %q, want %q", got, "Seeded Name")
	}
}
