// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// updateRecorder is a runner profile service that keeps the update
// requests it receives.
type updateRecorder struct {
	sandrunv1connect.UnimplementedRunnerProfileServiceHandler
	current *sandrunv1.RunnerProfile
	mu      sync.Mutex
	gets    int
	updates []*sandrunv1.UpdateRunnerProfileRequest
	creates []*sandrunv1.CreateRunnerProfileRequest
}

func (u *updateRecorder) CreateRunnerProfile(_ context.Context, req *connect.Request[sandrunv1.CreateRunnerProfileRequest]) (*connect.Response[sandrunv1.CreateRunnerProfileResponse], error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.creates = append(u.creates, proto.CloneOf(req.Msg))
	// Like the production rules, reject every Windows guest, whatever its source.
	if req.Msg.GetProfile().GetGuestOs() == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid guest_os: WINDOWS runner profiles are not supported yet: OwnSand Windows guests require NONE networking, but SandRun requires OUTBOUND"))
	}
	return connect.NewResponse(&sandrunv1.CreateRunnerProfileResponse{Profile: proto.CloneOf(req.Msg.GetProfile())}), nil
}

func (u *updateRecorder) GetRunnerProfile(context.Context, *connect.Request[sandrunv1.GetRunnerProfileRequest]) (*connect.Response[sandrunv1.GetRunnerProfileResponse], error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.gets++
	return connect.NewResponse(&sandrunv1.GetRunnerProfileResponse{Profile: proto.CloneOf(u.current)}), nil
}

func (u *updateRecorder) UpdateRunnerProfile(_ context.Context, req *connect.Request[sandrunv1.UpdateRunnerProfileRequest]) (*connect.Response[sandrunv1.UpdateRunnerProfileResponse], error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.updates = append(u.updates, proto.CloneOf(req.Msg))
	return connect.NewResponse(&sandrunv1.UpdateRunnerProfileResponse{Profile: proto.CloneOf(u.current)}), nil
}

// TestProfileUpdateMask checks that each update sends only the fields named
// by flags and makes no GetRunnerProfile call.
func TestProfileUpdateMask(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	rec := &updateRecorder{current: &sandrunv1.RunnerProfile{
		RunnerProfileId: "p1", Resources: &sandrunv1.Resources{VcpuCount: 4, MemoryMib: 8192, DiskGib: 64},
	}}
	path, h := sandrunv1connect.NewRunnerProfileServiceHandler(rec)
	mux := http.NewServeMux()
	mux.Handle(path, h)
	// The SDK speaks HTTP/2 without TLS, like the sandruntest server.
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	f.env[EnvAPIURL] = srv.URL

	for _, tc := range []struct {
		name    string
		flags   []string
		paths   []string
		profile *sandrunv1.RunnerProfile
	}{
		{
			name:  "vCPU and disk with image",
			flags: []string{"--vcpu", "8", "--disk-gib", "96", "--image", "linux"},
			paths: []string{"base_image", "resources.vcpu_count", "resources.disk_gib"},
			profile: &sandrunv1.RunnerProfile{
				Resources: &sandrunv1.Resources{VcpuCount: 8, DiskGib: 96},
				Source:    &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_LINUX},
			},
		},
		{
			name:    "memory only",
			flags:   []string{"--memory-mib", "16384"},
			paths:   []string{"resources.memory_mib"},
			profile: &sandrunv1.RunnerProfile{Resources: &sandrunv1.Resources{MemoryMib: 16384}},
		},
		{
			name:  "all resources with template",
			flags: []string{"--template", "tpl", "--vcpu", "2", "--memory-mib", "4096", "--disk-gib", "32"},
			paths: []string{"ownsand_template_id", "resources"},
			profile: &sandrunv1.RunnerProfile{
				Resources: &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 4096, DiskGib: 32},
				Source:    &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: "tpl"},
			},
		},
		{
			name:    "name only",
			flags:   []string{"--name", "renamed"},
			paths:   []string{"name"},
			profile: &sandrunv1.RunnerProfile{Name: "renamed"},
		},
		{
			name:    "maximum TTL",
			flags:   []string{"--max-ttl", "7d"},
			paths:   []string{"max_ttl"},
			profile: &sandrunv1.RunnerProfile{MaxTtl: durationpb.New(7 * 24 * time.Hour)},
		},
		{
			name:    "no maximum TTL",
			flags:   []string{"--idle-ttl", "12h", "--max-ttl", "none"},
			paths:   []string{"idle_ttl", "max_ttl"},
			profile: &sandrunv1.RunnerProfile{IdleTtl: durationpb.New(12 * time.Hour)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := f.run("", append([]string{"--org", f.org, "profile", "update", "p1"}, tc.flags...)...)
			if r.code != 0 {
				t.Fatalf("SandRun exited %d: %s%s", r.code, r.stdout, r.stderr)
			}
			rec.mu.Lock()
			defer rec.mu.Unlock()
			if rec.gets != 0 || len(rec.updates) != 1 {
				t.Fatalf("GetRunnerProfile calls = %d, UpdateRunnerProfile calls = %d, want 0 and 1", rec.gets, len(rec.updates))
			}
			got := rec.updates[0]
			rec.updates = nil
			if !slices.Equal(got.GetUpdateMask().GetPaths(), tc.paths) {
				t.Errorf("update paths = %v, want %v", got.GetUpdateMask().GetPaths(), tc.paths)
			}
			if !proto.Equal(got.GetProfile(), tc.profile) {
				t.Errorf("update profile = %v, want %v", got.GetProfile(), tc.profile)
			}
		})
	}
	if r := f.run("", "--org", f.org, "profile", "update", "p1"); r.code != ExitUsage {
		t.Fatalf("update without flags = %d", r.code)
	}
	// Only --max-ttl has the value none.
	if r := f.run("", "--org", f.org, "profile", "update", "p1", "--idle-ttl", "none"); r.code != ExitUsage || !strings.Contains(r.stderr, "--idle-ttl") {
		t.Fatalf("--idle-ttl none = %d %s", r.code, r.stderr)
	}
	for _, flags := range [][]string{nil, {"--max-ttl", "none"}} {
		r := f.run("", append([]string{"--org", f.org, "profile", "create", "--name", "unlimited", "--kind", "dev-session", "--os", "linux", "--idle-ttl", "1h"}, flags...)...)
		if r.code != 0 {
			t.Fatalf("create %v = %d %s", flags, r.code, r.stderr)
		}
		rec.mu.Lock()
		if p := rec.creates[len(rec.creates)-1].GetProfile(); p.GetMaxTtl() != nil || p.GetIdleTtl().AsDuration() != time.Hour {
			t.Errorf("create %v sent %v", flags, p)
		}
		rec.mu.Unlock()
	}
}

// TestProfileWindowsBaseImage checks that Windows base images are rejected
// before any write RPC, that a Windows guest with a template reaches the
// service and shows its rejection, that the help lists only supported base
// images and states the Windows limit, and that a supported base image still
// reaches the service.
func TestProfileWindowsBaseImage(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	rec := &updateRecorder{current: &sandrunv1.RunnerProfile{RunnerProfileId: "p1"}}
	path, h := sandrunv1connect.NewRunnerProfileServiceHandler(rec)
	mux := http.NewServeMux()
	mux.Handle(path, h)
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	f.env[EnvAPIURL] = srv.URL

	base := []string{"--org", f.org, "profile"}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"create default from windows guest", []string{"create", "--name", "win", "--kind", "github-job", "--os", "windows"}},
		{"create explicit windows image", []string{"create", "--name", "win", "--kind", "github-job", "--os", "windows", "--image", "windows"}},
		{"create windows guest with linux image", []string{"create", "--name", "win", "--kind", "github-job", "--os", "windows", "--image", "linux"}},
		{"create windows guest with macos image", []string{"create", "--name", "win", "--kind", "github-job", "--os", "windows", "--image", "macos"}},
		{"update explicit windows image", []string{"update", "p1", "--image", "windows"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := f.run("", append(append([]string{}, base...), tc.args...)...)
			if r.code != ExitUsage || !strings.Contains(r.stderr, "Windows guest profiles cannot currently be saved") || !strings.Contains(r.stderr, "--template") {
				t.Fatalf("exit = %d, stderr = %q, want %d saying that Windows profiles cannot be saved, even with --template", r.code, r.stderr, ExitUsage)
			}
			rec.mu.Lock()
			defer rec.mu.Unlock()
			if len(rec.creates) != 0 || len(rec.updates) != 0 {
				t.Fatalf("creates = %d, updates = %d, want no write RPC", len(rec.creates), len(rec.updates))
			}
		})
	}

	t.Run("windows guest with template", func(t *testing.T) {
		r := f.run("", append(append([]string{}, base...), "create", "--name", "win", "--kind", "github-job", "--os", "windows", "--template", "tpl")...)
		if r.code == 0 || r.code == ExitUsage {
			t.Fatalf("exit = %d, want the failure exit code of an API error: %s%s", r.code, r.stdout, r.stderr)
		}
		if !strings.Contains(r.stderr, "invalid_argument") || !strings.Contains(r.stderr, "WINDOWS runner profiles are not supported yet") {
			t.Errorf("stderr = %q, want the invalid_argument rejection of the API", r.stderr)
		}
		rec.mu.Lock()
		defer rec.mu.Unlock()
		if len(rec.creates) != 1 || rec.creates[0].GetProfile().GetOwnsandTemplateId() != "tpl" {
			t.Fatalf("creates = %v, want one create with template tpl", rec.creates)
		}
		rec.creates = nil
	})

	t.Run("linux control", func(t *testing.T) {
		r := f.run("", append(append([]string{}, base...), "create", "--name", "lin", "--kind", "github-job", "--os", "linux")...)
		if r.code != 0 {
			t.Fatalf("SandRun exited %d: %s%s", r.code, r.stdout, r.stderr)
		}
		rec.mu.Lock()
		defer rec.mu.Unlock()
		if len(rec.creates) != 1 || rec.creates[0].GetProfile().GetBaseImage() != sandrunv1.GuestOs_GUEST_OS_LINUX {
			t.Fatalf("creates = %v, want one create with the linux base image", rec.creates)
		}
	})

	t.Run("macos guest with explicit macos image", func(t *testing.T) {
		rec.mu.Lock()
		rec.creates = nil
		rec.mu.Unlock()
		r := f.run("", append(append([]string{}, base...), "create", "--name", "mac", "--kind", "github-job", "--os", "macos", "--image", "macos")...)
		if r.code != 0 {
			t.Fatalf("SandRun exited %d: %s%s", r.code, r.stdout, r.stderr)
		}
		rec.mu.Lock()
		defer rec.mu.Unlock()
		if len(rec.creates) != 1 ||
			rec.creates[0].GetProfile().GetGuestOs() != sandrunv1.GuestOs_GUEST_OS_MACOS ||
			rec.creates[0].GetProfile().GetBaseImage() != sandrunv1.GuestOs_GUEST_OS_MACOS {
			t.Fatalf("creates = %v, want one create with the macos guest and the macos base image", rec.creates)
		}
	})

	for _, tc := range []struct {
		sub  string
		want []string
	}{
		{"create", []string{"cannot currently be saved, even with a template"}},
		{"update", []string{"cannot currently be saved, even with a template", "omit --image and --template to keep the current source"}},
	} {
		t.Run(tc.sub+" help", func(t *testing.T) {
			r := f.run("", append(append([]string{}, base...), tc.sub, "--help")...)
			out := r.stdout + r.stderr
			// Check the --template entry: the text of another flag must not
			// satisfy the expectation.
			_, entry, _ := strings.Cut(out, "-template value\n")
			entry, _, _ = strings.Cut(entry, "\n")
			for _, want := range tc.want {
				if r.code != 0 || !strings.Contains(entry, want) {
					t.Fatalf("exit = %d, --template help = %q, want %q", r.code, entry, want)
				}
			}
			if strings.Contains(out, "a windows guest requires --template") || strings.Contains(out, "base image: linux, macos or windows") {
				t.Errorf("help advertises a Windows base image: %q", out)
			}
		})
	}
}
