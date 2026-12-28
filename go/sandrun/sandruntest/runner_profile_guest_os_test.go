// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"errors"
	"net/http"
	"slices"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestCreateRunnerProfileGuestOS(t *testing.T) {
	t.Parallel()

	// The message of sandrun-api (profile.Rules.CheckGuestOS).
	const windowsMessage = "invalid guest_os: WINDOWS runner profiles are not supported yet: " +
		"OwnSand Windows guests require NONE networking, but SandRun requires OUTBOUND. " +
		"Select LINUX or MACOS and a matching source."
	const (
		devSession = sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION
		githubJob  = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB
		windows    = sandrunv1.GuestOs_GUEST_OS_WINDOWS
	)

	for _, allowWindows := range []bool{false, true} {
		subtest := "default"
		if allowWindows {
			subtest = "AllowWindowsGuests"
		}
		t.Run(subtest, func(t *testing.T) {
			t.Parallel()

			s := New()
			t.Cleanup(s.Close)
			s.AllowWindowsGuests = allowWindows
			org := s.AddOrganization("guest os").GetOrganizationId()
			profiles := sandrunv1connect.NewRunnerProfileServiceClient(http.DefaultClient, s.URL)
			profile := func(name string, kind sandrunv1.WorkloadKind, os sandrunv1.GuestOs) *sandrunv1.RunnerProfile {
				p := &sandrunv1.RunnerProfile{
					Name: name, WorkloadKind: kind, GuestOs: os,
					Source:      &sandrunv1.RunnerProfile_BaseImage{BaseImage: os},
					Resources:   &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 4096, DiskGib: 32},
					NetworkMode: sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND,
				}
				if kind == devSession {
					p.WorkspacePath = t.TempDir()
				}
				return p
			}
			create := func(p *sandrunv1.RunnerProfile) error {
				_, err := profiles.CreateRunnerProfile(t.Context(), listTestRequest(&sandrunv1.CreateRunnerProfileRequest{
					OrganizationId: org, Profile: p,
				}))
				return err
			}
			listed := func() []string {
				res, err := profiles.ListRunnerProfiles(t.Context(), listTestRequest(&sandrunv1.ListRunnerProfilesRequest{OrganizationId: org}))
				if err != nil {
					t.Fatal(err)
				}
				var names []string
				for _, p := range res.Msg.GetProfiles() {
					names = append(names, p.GetName())
				}
				slices.Sort(names)
				return names
			}

			agentIntegration := profile("windows-agent", devSession, windows)
			agentIntegration.AgentIntegrationId = "integration"
			// The guest OS check runs before the checks of the other fields.
			for _, rejected := range []*sandrunv1.RunnerProfile{
				profile("windows-dev", devSession, windows),
				profile("windows-job", githubJob, windows),
				profile("Windows Dev", devSession, windows),
				profile("", devSession, windows),
				profile("windows-kind", sandrunv1.WorkloadKind_WORKLOAD_KIND_UNSPECIFIED, windows),
				profile("windows-unknown-kind", sandrunv1.WorkloadKind(99), windows),
				agentIntegration,
			} {
				err := create(rejected)
				var rpcErr *connect.Error
				if !errors.As(err, &rpcErr) || rpcErr.Code() != connect.CodeInvalidArgument || rpcErr.Message() != windowsMessage {
					t.Errorf("CreateRunnerProfile(%q, %v) error = %v, want invalid_argument: %s",
						rejected.GetName(), rejected.GetWorkloadKind(), err, windowsMessage)
				}
				if got := listed(); len(got) != 0 {
					t.Fatalf("profiles after CreateRunnerProfile(%q) = %q, want none", rejected.GetName(), got)
				}
			}

			for _, accepted := range []*sandrunv1.RunnerProfile{
				profile("linux-dev", devSession, sandrunv1.GuestOs_GUEST_OS_LINUX),
				profile("linux-job", githubJob, sandrunv1.GuestOs_GUEST_OS_LINUX),
				profile("macos-dev", devSession, sandrunv1.GuestOs_GUEST_OS_MACOS),
				profile("macos-job", githubJob, sandrunv1.GuestOs_GUEST_OS_MACOS),
			} {
				if err := create(accepted); err != nil {
					t.Fatalf("CreateRunnerProfile(%q): %v", accepted.GetName(), err)
				}
			}
			want := []string{"linux-dev", "linux-job", "macos-dev", "macos-job"}
			if got := listed(); !slices.Equal(got, want) {
				t.Errorf("profiles = %q, want %q", got, want)
			}
		})
	}
}
