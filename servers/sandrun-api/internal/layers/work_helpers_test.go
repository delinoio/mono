// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
)

// workWorld is an organization with an ACTIVE OwnSand link.
type workWorld struct {
	*world
	osOrg string
}

func devProfileProto(name string, warm int32, priority sandrunv1.Priority) *sandrunv1.RunnerProfile {
	return &sandrunv1.RunnerProfile{
		Name: name, WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, WorkspacePath: "/home/dev/work",
		GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, Source: &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_LINUX},
		Resources: &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 2048, DiskGib: 10}, NetworkMode: sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND,
		IdleTtl: durationpb.New(time.Hour), MaxTtl: durationpb.New(4 * time.Hour), MaxQueueWait: durationpb.New(time.Hour),
		WarmCount: warm, Priority: priority,
	}
}

// useFakeWindowsTemplate allows tests to exercise Windows guest behavior
// against the fake OwnSand backend. Profile validation rejects a Windows
// template, so createProfile stores such a profile as a Linux profile and then
// rewrites the row, like a profile saved before the rejection existed.
func (w *workWorld) useFakeWindowsTemplate(p *sandrunv1.RunnerProfile) {
	id := api.NewID()
	w.fake.SetTemplate(w.osOrg, id, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	p.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: id}
}

func (w *workWorld) createProfile(t *testing.T, p *sandrunv1.RunnerProfile) string {
	t.Helper()
	windowsTemplate, windowsPath := "", p.GetWorkspacePath()
	if p.GetGuestOs() == sandrunv1.GuestOs_GUEST_OS_WINDOWS && p.GetOwnsandTemplateId() != "" {
		windowsTemplate = p.GetOwnsandTemplateId()
		p = proto.CloneOf(p)
		p.GuestOs = sandrunv1.GuestOs_GUEST_OS_LINUX
		p.Source = &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_LINUX}
		if windowsPath != "" {
			p.WorkspacePath = "/work"
		}
	}
	resp, err := w.env.User(w.org.Admin).Profile.CreateRunnerProfile(context.Background(), connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: p}))
	if err != nil {
		t.Fatal(err)
	}
	id := resp.Msg.GetProfile().GetRunnerProfileId()
	if windowsTemplate != "" {
		if _, err := w.env.DB.Pool.Exec(context.Background(), "UPDATE runner_profiles SET guest_os = $2, base_image = NULL, ownsand_template_id = $3, workspace_path = $4 WHERE runner_profile_id = $1",
			id, int16(sandrunv1.GuestOs_GUEST_OS_WINDOWS), windowsTemplate, windowsPath); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func (w *workWorld) runner(t *testing.T, id string) *sandrunv1.Runner {
	t.Helper()
	resp, err := w.env.User(w.org.Owner).Work.GetRunner(context.Background(), connect.NewRequest(&sandrunv1.GetRunnerRequest{OrganizationId: w.org.ID, RunnerId: id}))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg.GetRunner()
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// stays checks that cond holds for a while (several dispatcher passes).
func stays(t *testing.T, what string, cond func() bool) {
	t.Helper()
	until := time.Now().Add(700 * time.Millisecond)
	for time.Now().Before(until) {
		if !cond() {
			t.Fatalf("%s changed", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
