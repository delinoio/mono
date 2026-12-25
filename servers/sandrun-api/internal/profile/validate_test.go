// SPDX-License-Identifier: FSL-1.1-ALv2

package profile

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

const (
	linux   = sandrunv1.GuestOs_GUEST_OS_LINUX
	macos   = sandrunv1.GuestOs_GUEST_OS_MACOS
	windows = sandrunv1.GuestOs_GUEST_OS_WINDOWS
)

func devProfile() *Profile {
	return &Profile{
		Name: "linux-dev", Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, WorkspacePath: "/home/dev/work", GuestOS: linux,
		BaseImage: linux, Resources: Resources{VCPUCount: 2, MemoryMiB: 4096, DiskGiB: 20}, NetworkMode: sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND,
		IdleTTL: time.Hour, MaxTTL: 24 * time.Hour, Priority: sandrunv1.Priority_PRIORITY_NORMAL, MaxQueueWait: 10 * time.Minute,
	}
}

func agentProfile(guest sandrunv1.GuestOs) *Profile {
	p := devProfile()
	p.Kind, p.WorkspacePath, p.AgentIntegrationID, p.GuestOS, p.BaseImage = sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION, "", "01900000-0000-7000-8000-000000000001", guest, guest
	return p
}

func TestValidateAcceptsValidProfiles(t *testing.T) {
	if err := Validate(devProfile(), 0); err != nil {
		t.Fatal(err)
	}
	gh := devProfile()
	gh.Kind, gh.WorkspacePath, gh.GuestOS, gh.BaseImage, gh.WarmCount = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, "", macos, macos, 10
	gh.MaxQueueWait = 24 * time.Hour
	if err := Validate(gh, 0); err != nil {
		t.Fatal(err)
	}
	tmpl := devProfile()
	tmpl.BaseImage, tmpl.TemplateID = 0, "01900000-0000-7000-8000-000000000002"
	if err := Validate(tmpl, 0); err != nil {
		t.Fatal(err)
	}
	if gh.GitHubLabel() != "sandrun-linux-dev" || devProfile().GitHubLabel() != "" {
		t.Fatal("github label")
	}
	if DefaultPriority(sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB) != sandrunv1.Priority_PRIORITY_HIGH ||
		DefaultPriority(sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION) != sandrunv1.Priority_PRIORITY_NORMAL ||
		DefaultPriority(sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION) != sandrunv1.Priority_PRIORITY_NORMAL {
		t.Fatal("default priorities")
	}
}

func TestValidateResourceLimits(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Resources)
		want   string
	}{
		{"zero vCPU", func(r *Resources) { r.VCPUCount = 0 }, "invalid resources.vcpu_count: must be greater than zero"},
		{"negative vCPU", func(r *Resources) { r.VCPUCount = -1 }, "invalid resources.vcpu_count: must be greater than zero"},
		{"over vCPU limit", func(r *Resources) { r.VCPUCount = 1025 }, "invalid resources.vcpu_count: must be at most 1024"},
		{"zero memory", func(r *Resources) { r.MemoryMiB = 0 }, "invalid resources.memory_mib: must be greater than zero"},
		{"negative memory", func(r *Resources) { r.MemoryMiB = -1 }, "invalid resources.memory_mib: must be greater than zero"},
		{"over memory limit", func(r *Resources) { r.MemoryMiB = 16777217 }, "invalid resources.memory_mib: must be at most 16777216"},
		{"zero disk", func(r *Resources) { r.DiskGiB = 0 }, "invalid resources.disk_gib: must be greater than zero"},
		{"negative disk", func(r *Resources) { r.DiskGiB = -1 }, "invalid resources.disk_gib: must be greater than zero"},
		{"over disk limit", func(r *Resources) { r.DiskGiB = 1048577 }, "invalid resources.disk_gib: must be at most 1048576"},
		// Two invalid resources: vCPU is reported before memory, and memory
		// before disk.
		{"zero vCPU before zero memory", func(r *Resources) { r.VCPUCount, r.MemoryMiB = 0, 0 }, "invalid resources.vcpu_count: must be greater than zero"},
		{"over vCPU limit before zero memory", func(r *Resources) { r.VCPUCount, r.MemoryMiB = 1025, 0 }, "invalid resources.vcpu_count: must be at most 1024"},
		{"zero memory before zero disk", func(r *Resources) { r.MemoryMiB, r.DiskGiB = 0, 0 }, "invalid resources.memory_mib: must be greater than zero"},
		{"over memory limit before zero disk", func(r *Resources) { r.MemoryMiB, r.DiskGiB = 16777217, 0 }, "invalid resources.memory_mib: must be at most 16777216"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := devProfile()
			tc.mutate(&p.Resources)
			if err := Validate(p, 0); connect.CodeOf(err) != connect.CodeInvalidArgument || err.Error() != "invalid_argument: "+tc.want {
				t.Fatalf("Validate() = %v, want invalid_argument: %s", err, tc.want)
			}
		})
	}

	p := devProfile()
	p.Resources = Resources{VCPUCount: 1, MemoryMiB: 1, DiskGiB: 1}
	if err := Validate(p, 0); err != nil {
		t.Fatalf("Validate() at the resource minima: %v", err)
	}
	p.Resources = Resources{VCPUCount: 1024, MemoryMiB: 16777216, DiskGiB: 1048576}
	if err := Validate(p, 0); err != nil {
		t.Fatalf("Validate() at the resource limits: %v", err)
	}
}

// TestValidateDurationBoundaries uses millisecond offsets, so a comparison
// that truncates a duration to whole seconds fails.
func TestValidateDurationBoundaries(t *testing.T) {
	const (
		waitErr      = "invalid_argument: invalid max_queue_wait: must be greater than zero and at most 24h0m0s"
		codexWaitErr = "invalid_argument: invalid max_queue_wait: must be greater than zero and at most 5m0s"
		ttlErr       = "invalid_argument: invalid ttl: invalid max_ttl: must be at most 7 days"
	)
	codexRules := Rules{CodexGuestOSes: []sandrunv1.GuestOs{linux}}
	for _, tc := range []struct {
		name   string
		codex  bool
		mutate func(*Profile)
		// wantErr is empty for an accepted row.
		wantErr string
	}{
		{"1ms queue wait", false, func(p *Profile) { p.MaxQueueWait = time.Millisecond }, ""},
		{"queue wait 1ms over a day", false, func(p *Profile) { p.MaxQueueWait = 24*time.Hour + time.Millisecond }, waitErr},
		{"Codex queue wait 1ms over 5 minutes", true, func(p *Profile) { p.MaxQueueWait = 5*time.Minute + time.Millisecond }, codexWaitErr},
		{"max ttl of 7 days", false, func(p *Profile) { p.MaxTTL = 7 * 24 * time.Hour }, ""},
		{"max ttl 1ms over 7 days", false, func(p *Profile) { p.MaxTTL = 7*24*time.Hour + time.Millisecond }, ttlErr},
		{"no max ttl", false, func(p *Profile) { p.MaxTTL = 0 }, ""},
		{"idle ttl of 7 days without max ttl", false, func(p *Profile) { p.IdleTTL, p.MaxTTL = 7*24*time.Hour, 0 }, ""},
		{"idle ttl 1ms over 7 days without max ttl", false, func(p *Profile) { p.IdleTTL, p.MaxTTL = 7*24*time.Hour+time.Millisecond, 0 },
			"invalid_argument: invalid ttl: invalid idle_ttl: must be at most 7 days without max_ttl"},
		{"no idle ttl without max ttl", false, func(p *Profile) { p.IdleTTL, p.MaxTTL = 0, 0 },
			"invalid_argument: invalid ttl: invalid idle_ttl: must be greater than zero"},
		{"agent session without max ttl", true, func(p *Profile) { p.MaxTTL = 0 }, "invalid_argument: invalid max_ttl: is required"},
		{"GitHub job without max ttl", false, func(p *Profile) {
			p.Kind, p.WorkspacePath, p.MaxTTL = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, "", 0
		}, "invalid_argument: invalid max_ttl: is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, rules, vendor := devProfile(), DefaultRules(), sandrunv1.AgentVendor_AGENT_VENDOR_UNSPECIFIED
			if tc.codex {
				p, rules, vendor = agentProfile(linux), codexRules, sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
			}
			tc.mutate(p)
			err := rules.Validate(p, vendor)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if connect.CodeOf(err) != connect.CodeInvalidArgument || err == nil || err.Error() != tc.wantErr {
				t.Fatalf("Validate() = %v, want %s", err, tc.wantErr)
			}
		})
	}
}

func TestValidateRejects(t *testing.T) {
	for name, mutate := range map[string]func(p *Profile){
		"empty name":            func(p *Profile) { p.Name = "" },
		"upper case name":       func(p *Profile) { p.Name = "Linux" },
		"leading hyphen":        func(p *Profile) { p.Name = "-a" },
		"double hyphen":         func(p *Profile) { p.Name = "a--b" },
		"41 characters":         func(p *Profile) { p.Name = strings.Repeat("a", 41) },
		"no kind":               func(p *Profile) { p.Kind = 0 },
		"no guest os":           func(p *Profile) { p.GuestOS = 0 },
		"integration on dev":    func(p *Profile) { p.AgentIntegrationID = "01900000-0000-7000-8000-000000000001" },
		"no workspace":          func(p *Profile) { p.WorkspacePath = "" },
		"relative workspace":    func(p *Profile) { p.WorkspacePath = "work" },
		"windows workspace":     func(p *Profile) { p.WorkspacePath = `C:\work` },
		"trailing slash":        func(p *Profile) { p.WorkspacePath = "/work/" },
		"dot dot":               func(p *Profile) { p.WorkspacePath = "/work/../etc" },
		"root workspace":        func(p *Profile) { p.WorkspacePath = "/" },
		"control character":     func(p *Profile) { p.WorkspacePath = "/wo\nrk" },
		"two sources":           func(p *Profile) { p.TemplateID = "01900000-0000-7000-8000-000000000002" },
		"no source":             func(p *Profile) { p.BaseImage = 0 },
		"other base image":      func(p *Profile) { p.BaseImage = macos },
		"bad template id":       func(p *Profile) { p.BaseImage, p.TemplateID = 0, "x" },
		"no network mode":       func(p *Profile) { p.NetworkMode = 0 },
		"no idle ttl":           func(p *Profile) { p.IdleTTL = 0 },
		"max ttl over 7 days":   func(p *Profile) { p.MaxTTL = 7*24*time.Hour + time.Second },
		"idle above max":        func(p *Profile) { p.IdleTTL = 25 * time.Hour },
		"no priority":           func(p *Profile) { p.Priority = 0 },
		"no queue wait":         func(p *Profile) { p.MaxQueueWait = 0 },
		"queue wait over a day": func(p *Profile) { p.MaxQueueWait = 24*time.Hour + time.Second },
		"warm count 11":         func(p *Profile) { p.WarmCount = 11 },
		"negative warm count":   func(p *Profile) { p.WarmCount = -1 },
	} {
		p := devProfile()
		mutate(p)
		if err := Validate(p, 0); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Start from a profile that validates, so the only defect is the workspace
	// path and a regression that accepts the field cannot hide behind another
	// invalid field.
	ghWorkspace := devProfile()
	ghWorkspace.Kind, ghWorkspace.WorkspacePath, ghWorkspace.GuestOS, ghWorkspace.BaseImage = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, "", macos, macos
	if err := Validate(ghWorkspace, 0); err != nil {
		t.Fatalf("valid GITHUB_JOB profile: %v", err)
	}
	ghWorkspace.WorkspacePath = "/w"
	if err := Validate(ghWorkspace, 0); connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "invalid workspace_path: must be absent for") {
		t.Errorf("workspace on GITHUB_JOB: %v", err)
	}
	ag := agentProfile(linux)
	ag.AgentIntegrationID = ""
	if err := Validate(ag, sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("agent without integration: %v", err)
	}
}

func TestAgentGuestOSes(t *testing.T) {
	const (
		codexNoGuestOS = "invalid_argument: invalid guest_os: no guest OS is verified for OPENAI_CODEX yet"
		// Codex profiles accept at most five minutes of queue wait. The
		// shared dev profile waits ten minutes, so a Codex row that kept it
		// could fail on the queue wait instead of the guest OS.
		codexQueueWait = 5 * time.Minute
	)
	for _, tc := range []struct {
		vendor sandrunv1.AgentVendor
		guest  sandrunv1.GuestOs
		ok     bool
		// wantErr is the exact error of a rejected row.
		wantErr string
	}{
		{sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE, linux, true, ""},
		{sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE, macos, true, ""},
		{sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE, windows, false, "invalid_argument: invalid guest_os: " + sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE.String() + " does not support " + windows.String()},
		// Cursor and Devin support Linux, macOS and Windows workers.
		{sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR, linux, true, ""},
		{sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR, macos, true, ""},
		{sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR, windows, true, ""},
		{sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN, linux, true, ""},
		{sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN, macos, true, ""},
		{sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN, windows, true, ""},
		// Interim rule: no guest OS is verified for Codex yet, although the
		// adapter has scripts for the candidates.
		{sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX, linux, false, codexNoGuestOS},
		{sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX, macos, false, codexNoGuestOS},
		{sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX, windows, false, codexNoGuestOS},
	} {
		p := agentProfile(tc.guest)
		p.BaseImage, p.TemplateID = 0, "01900000-0000-7000-8000-000000000002"
		if tc.vendor == sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX {
			p.MaxQueueWait = codexQueueWait
		}
		// The vendor table lists the guest OSes of the adapters. The
		// production rules also reject WINDOWS (see TestWindowsGuestRejected).
		// The Codex rows use an empty verified set, so the guest OS is the
		// only defect that can reject them.
		err := Rules{WindowsGuests: true, CodexGuestOSes: nil}.Validate(p, tc.vendor)
		if tc.ok {
			if err != nil {
				t.Errorf("%v on %v: %v", tc.vendor, tc.guest, err)
			}
			continue
		}
		if connect.CodeOf(err) != connect.CodeInvalidArgument || err == nil || err.Error() != tc.wantErr {
			t.Errorf("%v on %v: %v, want %s", tc.vendor, tc.guest, err, tc.wantErr)
		}
	}
}

func TestWindowsGuestRejected(t *testing.T) {
	const want = "WINDOWS runner profiles are not supported yet"
	for name, mutate := range map[string]func(*Profile){
		"base image": func(p *Profile) { p.GuestOS, p.BaseImage, p.WorkspacePath = windows, windows, `C:\work` },
		"template": func(p *Profile) {
			p.GuestOS, p.BaseImage, p.TemplateID, p.WorkspacePath = windows, 0, "01900000-0000-7000-8000-000000000002", `C:\work`
		},
		"github job": func(p *Profile) {
			p.Kind, p.GuestOS, p.BaseImage, p.WorkspacePath = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, windows, windows, ""
		},
	} {
		p := devProfile()
		mutate(p)
		err := Validate(p, 0)
		if connect.CodeOf(err) != connect.CodeInvalidArgument || err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "OUTBOUND") {
			t.Errorf("%s: %v", name, err)
		}
		if err := (Rules{WindowsGuests: true}).Validate(p, 0); err != nil {
			t.Errorf("%s with Windows guests enabled: %v", name, err)
		}
	}
	for _, g := range []sandrunv1.GuestOs{linux, macos} {
		if !DefaultRules().GuestOSSupported(g) {
			t.Errorf("%v must stay supported", g)
		}
	}
	if got := DefaultRules().UnsupportedGuestOSes(); len(got) != 1 || got[0] != windows {
		t.Errorf("unsupported guest OSes = %v", got)
	}
	if got := (Rules{WindowsGuests: true}).UnsupportedGuestOSes(); len(got) != 0 {
		t.Errorf("unsupported with Windows guests = %v", got)
	}
}

func TestCodexQueueWait(t *testing.T) {
	rules := Rules{CodexGuestOSes: []sandrunv1.GuestOs{linux}}
	p := agentProfile(linux)
	p.MaxQueueWait = 5 * time.Minute
	if err := rules.Validate(p, sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX); err != nil {
		t.Fatal(err)
	}
	// Use a valid 5-minute wait so only the guest OS can cause the rejection.
	unverified := agentProfile(macos)
	unverified.MaxQueueWait = 5 * time.Minute
	err := rules.Validate(unverified, sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX)
	if connect.CodeOf(err) != connect.CodeInvalidArgument || err == nil || !strings.Contains(err.Error(), "is not verified for OPENAI_CODEX") {
		t.Fatalf("a guest OS outside the rules: %v", err)
	}
	p.MaxQueueWait = 5*time.Minute + time.Second
	if err := rules.Validate(p, sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("over 5 minutes: %v", err)
	}
	if err := rules.Validate(p, sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR); err != nil {
		t.Fatalf("other vendors allow more: %v", err)
	}
}

func TestWorkspacePaths(t *testing.T) {
	for _, tc := range []struct {
		guest sandrunv1.GuestOs
		path  string
		ok    bool
	}{
		{linux, "/home/dev/work", true},
		{macos, "/Users/dev/work", true},
		{linux, "/work/NUL", true},
		{macos, "/work/NUL", true},
		{windows, `C:\work`, true},
		{windows, `d:\src\app`, true},
		{windows, `C:\work\console.txt`, true},
		{windows, `C:\work\aux-file`, true},
		{windows, `C:\work\COM10`, true},
		{windows, `C:\work\NUL`, false},
		{windows, `C:\work\nUl.tar.gz`, false},
		{windows, `C:\work\NUL .txt`, false},
		{windows, `C:\work\AUX\app`, false},
		{windows, `C:\work\COM¹.log`, false},
		{windows, `C:\work\LPT9`, false},
		{windows, `C:\work\lpt³.txt`, false},
		{windows, `C:\work\CONIN$`, false},
		{windows, `C:\work\conout$.txt`, false},
		{windows, `C:\PRN\work`, false},
		{windows, `C:\work\CON`, false},
		{windows, `C:/work`, false},
		{windows, `C:\`, false},
		{windows, `\\server\share`, false},
		{windows, `C:\a\`, false},
		{windows, `C:\a?b`, false},
		{windows, `C:\a.`, false},
		{windows, "/work", false},
		{linux, `C:\work`, false},
		{linux, "/a//b", false},
		{linux, "/a/./b", false},
		// TestWorkspacePathByteLimits covers the total limits (1024 bytes, and
		// 959 bytes on macOS) with a short final segment, so that they do not
		// depend on the final segment limit.
		{0, "/a", false},
		// The final segment leaves room for the longest sibling name.
		{linux, "/" + strings.Repeat("a", MaxWorkspaceFinalSegment), true},
		{linux, "/" + strings.Repeat("a", MaxWorkspaceFinalSegment+1), false},
		{linux, "/" + strings.Repeat("a", 250), false},
		{macos, "/" + strings.Repeat("a", MaxWorkspaceFinalSegment+1), false},
		// A Linux parent component keeps the 255 UTF-8 byte file name limit of
		// ext4, and the final component and the total limit stay as before.
		{linux, "/" + strings.Repeat("a", 255) + "/work", true},
		{linux, "/" + strings.Repeat("a", 256) + "/work", false},
		{linux, "/" + strings.Repeat("a", 300) + "/work", false},
		{linux, "/home/" + strings.Repeat("a", 256) + "/work/project", false},
		{linux, "/" + strings.Repeat("a", 255) + "/" + strings.Repeat("a", MaxWorkspaceFinalSegment), true},
		{linux, "/" + strings.Repeat("a", 255) + "/" + strings.Repeat("a", MaxWorkspaceFinalSegment+1), false},
		{linux, "/" + strings.Repeat("a", 255) + "/" + strings.Repeat("b", 255) + "/" + strings.Repeat("c", 255) + "/" + strings.Repeat("d", 255) + "/w", false},
		{linux, "/" + strings.Repeat("a", 255) + "/" + strings.Repeat("b", 255) + "/" + strings.Repeat("c", 255) + "/w", true},
		// The Linux parent limit counts UTF-8 bytes, not characters or UTF-16
		// code units, unlike the macOS limit.
		{linux, "/" + strings.Repeat("é", 127) + "a/work", true},
		{linux, "/" + strings.Repeat("é", 128) + "/work", false},
		{linux, "/" + strings.Repeat("é", 150) + "/work", false},
		{linux, "/" + strings.Repeat("€", 85) + "/work", true},
		{linux, "/" + strings.Repeat("€", 86) + "/work", false},
		{linux, "/" + strings.Repeat("\U0001F600", 63) + "aaa/work", true},
		{linux, "/" + strings.Repeat("\U0001F600", 63) + "aaaa/work", false},
		{linux, "/" + strings.Repeat("\U0001F600", 64) + "/work", false},
		{linux, "/" + strings.Repeat("e\u0301", 85) + "/work", true},
		{linux, "/" + strings.Repeat("e\u0301", 86) + "/work", false},
		// A macOS parent component keeps the 255 UTF-16 code unit file name limit, and
		// the final component and the total limit stay as before.
		{macos, "/" + strings.Repeat("a", 255) + "/work", true},
		{macos, "/" + strings.Repeat("a", 256) + "/work", false},
		{macos, "/home/" + strings.Repeat("a", 256) + "/work/project", false},
		{macos, "/" + strings.Repeat("a", 255) + "/" + strings.Repeat("a", MaxWorkspaceFinalSegment), true},
		{macos, "/" + strings.Repeat("a", 255) + "/" + strings.Repeat("a", MaxWorkspaceFinalSegment+1), false},
		{macos, "/" + strings.Repeat("a", 255) + "/" + strings.Repeat("b", 255) + "/" + strings.Repeat("c", 255) + "/" + strings.Repeat("d", 255) + "/w", false},
		{macos, "/" + strings.Repeat("a", 255) + "/" + strings.Repeat("b", 255) + "/" + strings.Repeat("c", 255) + "/w", true},
		// The macOS parent limit counts UTF-16 code units, the unit of the
		// HFS+ and APFS name limit, not UTF-8 bytes or code points. The cases
		// are the boundaries a native check on APFS (macOS 27.2.1) measured.
		{macos, "/" + strings.Repeat("é", 255) + "/work", true},
		{macos, "/" + strings.Repeat("é", 256) + "/work", false},
		{macos, "/" + strings.Repeat("€", 255) + "/work", true},
		{macos, "/" + strings.Repeat("€", 256) + "/work", false},
		{macos, "/" + strings.Repeat("\U0001F600", 127) + "/work", true},
		{macos, "/" + strings.Repeat("\U0001F600", 127) + "a/work", true},
		{macos, "/" + strings.Repeat("\U0001F600", 127) + "ab/work", false},
		{macos, "/" + strings.Repeat("\U0001F600", 128) + "/work", false},
		// 200 emoji are 400 units, so APFS rejects them. With "/w" the path is
		// 802 bytes, so the total limit of 959 bytes does not reject it.
		{macos, "/" + strings.Repeat("\U0001F600", 200) + "/w", false},
		{macos, "/" + strings.Repeat("e\u0301", 127) + "/work", true},
		{macos, "/" + strings.Repeat("e\u0301", 128) + "/work", false},
		// 150 two-byte characters are 300 bytes but only 150 code units.
		{macos, "/" + strings.Repeat("é", 150) + "/work", true},
		// Windows keeps only the total limit for earlier components.
		{windows, `C:\` + strings.Repeat("a", 256) + `\work`, true},
		{windows, `C:\` + strings.Repeat("a", MaxWorkspaceFinalSegment), true},
		{windows, `C:\` + strings.Repeat("a", MaxWorkspaceFinalSegment+1), false},
		// The limit counts UTF-8 bytes, not characters.
		{linux, "/" + strings.Repeat("é", MaxWorkspaceFinalSegment/2), true},
		{linux, "/" + strings.Repeat("é", MaxWorkspaceFinalSegment/2+1), false},
	} {
		if got := ValidWorkspacePath(tc.guest, tc.path); got != tc.ok {
			t.Errorf("%v %q = %v", tc.guest, tc.path, got)
		}
	}
}

// workspacePathOfLength returns a workspace path of exactly total bytes whose
// final segment has final bytes. The parent segments have at most 200 bytes,
// which is below every per-component limit, so only the total limit and the
// final segment limit can reject the path. prefix is "" for a POSIX path and
// "C:" for a Windows path.
func workspacePathOfLength(prefix, sep string, total, final int) string {
	var b strings.Builder
	b.WriteString(prefix)
	// remaining counts the bytes of the parent segments with their separators.
	remaining := total - len(prefix) - len(sep) - final
	for remaining > 0 {
		seg := min(remaining-len(sep), 200)
		// Do not leave a remainder that is only a separator.
		if remaining-len(sep)-seg == len(sep) {
			seg--
		}
		b.WriteString(sep + strings.Repeat("p", seg))
		remaining -= len(sep) + seg
	}
	b.WriteString(sep + strings.Repeat("f", final))
	return b.String()
}

// TestWorkspacePathByteLimits checks the total limit (1024 bytes, and 959
// bytes on macOS) and the final segment limit of 191 bytes independently. The
// limits are literals, not the exported constants, so that raising a constant
// fails the test. A total-limit case has a short final segment and a
// final-segment case stays under the total limit, so removing either clause
// fails its own cases.
func TestWorkspacePathByteLimits(t *testing.T) {
	const (
		totalLimit        = 1024
		macOSTotalLimit   = 959
		finalSegmentLimit = 191
		shortFinal        = 8
	)
	if MaxWorkspaceFinalSegment != finalSegmentLimit || maxWorkspacePath != totalLimit || MaxMacOSWorkspacePath != macOSTotalLimit {
		t.Errorf("limits = %d total, %d macOS total, %d final segment, want %d, %d and %d",
			maxWorkspacePath, MaxMacOSWorkspacePath, MaxWorkspaceFinalSegment, totalLimit, macOSTotalLimit, finalSegmentLimit)
	}
	for _, g := range []struct {
		guest  sandrunv1.GuestOs
		prefix string
		sep    string
		total  int
	}{
		{linux, "", "/", totalLimit},
		{macos, "", "/", macOSTotalLimit},
		{windows, "C:", `\`, totalLimit},
	} {
		check := func(name, path string, want bool) {
			t.Helper()
			if got := ValidWorkspacePath(g.guest, path); got != want {
				t.Errorf("%v %s (%d bytes, final segment %d bytes) = %v, want %v", g.guest, name, len(path), len(path)-strings.LastIndex(path, g.sep)-1, got, want)
			}
		}
		at := workspacePathOfLength(g.prefix, g.sep, g.total, shortFinal)
		over := workspacePathOfLength(g.prefix, g.sep, g.total+1, shortFinal)
		if len(at) != g.total || len(over) != g.total+1 {
			t.Fatalf("fixture lengths %d and %d", len(at), len(over))
		}
		check(fmt.Sprintf("%d total bytes", g.total), at, true)
		check(fmt.Sprintf("%d total bytes", g.total+1), over, false)
		check("191 byte final segment", workspacePathOfLength(g.prefix, g.sep, 400, finalSegmentLimit), true)
		check("192 byte final segment", workspacePathOfLength(g.prefix, g.sep, 400, finalSegmentLimit+1), false)
		// The final segment limit also holds at the total limit.
		check("191 byte final segment at the total limit", workspacePathOfLength(g.prefix, g.sep, g.total, finalSegmentLimit), true)
		check("192 byte final segment at the total limit", workspacePathOfLength(g.prefix, g.sep, g.total, finalSegmentLimit+1), false)
		// The limit counts UTF-8 bytes, not characters: 95 two-byte characters
		// and one ASCII byte are 191 bytes, and 96 two-byte characters are 192.
		prefix := g.prefix + g.sep + "work" + g.sep
		check("191 byte multibyte final segment", prefix+strings.Repeat("é", 95)+"a", true)
		check("192 byte multibyte final segment", prefix+strings.Repeat("é", 96), false)
		check("191 byte three-byte final segment", prefix+strings.Repeat("€", 63)+"aa", true)
		check("192 byte three-byte final segment", prefix+strings.Repeat("€", 64), false)
	}
}

// macOSSyncWorkspacePath returns the workspace path of the macOS guest
// pathname limit tests: `/System/Volumes/Data/private/tmp` (32 bytes), four
// 228-byte ASCII parents and the leaf, with one slash before each component.
// A 10-byte leaf makes 959 bytes, the macOS limit.
func macOSSyncWorkspacePath(leaf string) string {
	path := "/System/Volumes/Data/private/tmp"
	for _, c := range "abcd" {
		path += "/" + strings.Repeat(string(c), 228)
	}
	return path + "/" + leaf
}

// TestValidateMacOSWorkspacePathLimit: the macOS guest looks a path up in a
// buffer of PATH_MAX (1,024) bytes that includes the NUL, and sync appends up
// to 64 bytes of sibling suffix to the workspace path. A macOS DEV_SESSION
// workspace of 959 UTF-8 bytes is valid, 960 bytes returns invalid_argument
// for workspace_path that names the limit, and Linux keeps 1,024 bytes.
func TestValidateMacOSWorkspacePathLimit(t *testing.T) {
	// The 9 ASCII bytes and "é" are 11 bytes but 10 UTF-16 code units and 10
	// code points, so 960 bytes distinguishes bytes from the other units.
	leaf959 := strings.Repeat("l", 10)
	leaf960 := strings.Repeat("l", 11)
	leaf960Accent := strings.Repeat("l", 9) + "é"
	if n := len(macOSSyncWorkspacePath(leaf959)); n != 959 {
		t.Fatalf("959 byte fixture has %d bytes", n)
	}
	if n := len(macOSSyncWorkspacePath(leaf960)); n != 960 {
		t.Fatalf("960 byte fixture has %d bytes", n)
	}
	if n := len(macOSSyncWorkspacePath(leaf960Accent)); n != 960 {
		t.Fatalf("960 byte accent fixture has %d bytes", n)
	}
	for _, tc := range []struct {
		name  string
		guest sandrunv1.GuestOs
		path  string
		ok    bool
	}{
		{"macOS 959 bytes", macos, macOSSyncWorkspacePath(leaf959), true},
		{"macOS 960 bytes", macos, macOSSyncWorkspacePath(leaf960), false},
		{"macOS 960 bytes with a 2-byte leaf character", macos, macOSSyncWorkspacePath(leaf960Accent), false},
		{"macOS 959 bytes with a 2-byte leaf character", macos, macOSSyncWorkspacePath(strings.Repeat("l", 8) + "é"), true},
		{"macOS 1008 bytes", macos, "/" + strings.Repeat("a", 249) + "/" + strings.Repeat("b", 249) + "/" + strings.Repeat("c", 249) + "/" + strings.Repeat("d", 249) + "/project", false},
		{"Linux 959 bytes", linux, macOSSyncWorkspacePath(leaf959), true},
		{"Linux 960 bytes", linux, macOSSyncWorkspacePath(leaf960), true},
		{"Linux 1024 bytes", linux, macOSSyncWorkspacePath(strings.Repeat("l", 75)), true},
		{"Linux 1025 bytes", linux, macOSSyncWorkspacePath(strings.Repeat("l", 76)), false},
	} {
		p := devProfile()
		p.GuestOS, p.BaseImage, p.WorkspacePath = tc.guest, tc.guest, tc.path
		err := Validate(p, 0)
		if tc.ok {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		if connect.CodeOf(err) != connect.CodeInvalidArgument || err == nil ||
			!strings.Contains(err.Error(), "invalid workspace_path") {
			t.Errorf("%s: %v", tc.name, err)
		}
		if tc.guest == macos && !strings.Contains(err.Error(), "at most 959 UTF-8 bytes in total") {
			t.Errorf("%s: error does not name the 959 byte limit: %v", tc.name, err)
		}
	}
}

// TestValidateMacOSWorkspaceParentLimit: Create and update validate a
// DEV_SESSION profile with Validate, so a macOS profile with a parent
// component over 255 UTF-16 code units returns invalid_argument for
// workspace_path, and a 255-unit parent and the final component limit are
// unchanged.
func TestValidateMacOSWorkspaceParentLimit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		guest sandrunv1.GuestOs
		path  string
		ok    bool
	}{
		{"macOS 255 unit parent", macos, "/" + strings.Repeat("a", 255) + "/work", true},
		{"macOS 256 unit parent", macos, "/" + strings.Repeat("a", 256) + "/work", false},
		{"macOS 300 byte two-byte parent", macos, "/" + strings.Repeat("é", 150) + "/work", true},
		{"macOS 256 unit two-byte parent", macos, "/" + strings.Repeat("é", 256) + "/work", false},
		{"macOS 254 unit emoji parent", macos, "/" + strings.Repeat("\U0001F600", 127) + "/work", true},
		{"macOS 256 unit emoji parent", macos, "/" + strings.Repeat("\U0001F600", 128) + "/work", false},
		{"macOS 191 byte final component", macos, "/" + strings.Repeat("a", 255) + "/" + strings.Repeat("a", MaxWorkspaceFinalSegment), true},
		{"macOS 192 byte final component", macos, "/" + strings.Repeat("a", 255) + "/" + strings.Repeat("a", MaxWorkspaceFinalSegment+1), false},
	} {
		p := devProfile()
		p.GuestOS, p.BaseImage, p.WorkspacePath = tc.guest, tc.guest, tc.path
		err := Validate(p, 0)
		if tc.ok {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		if connect.CodeOf(err) != connect.CodeInvalidArgument || err == nil ||
			!strings.Contains(err.Error(), "invalid workspace_path") || !strings.Contains(err.Error(), "255 UTF-16 code units") {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

// TestValidateLinuxWorkspaceParentLimit: Create and update validate a
// DEV_SESSION profile with Validate, so a Linux profile with a parent
// component over 255 UTF-8 bytes returns invalid_argument for
// workspace_path, and a 255-byte parent, the final component limit and the
// limits of the other guest OSes are unchanged.
func TestValidateLinuxWorkspaceParentLimit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		guest sandrunv1.GuestOs
		path  string
		ok    bool
	}{
		{"Linux 255 byte parent", linux, "/" + strings.Repeat("a", 255) + "/work", true},
		{"Linux 256 byte parent", linux, "/" + strings.Repeat("a", 256) + "/work", false},
		{"Linux 300 byte parent", linux, "/" + strings.Repeat("a", 300) + "/work", false},
		{"Linux 255 byte two-byte parent", linux, "/" + strings.Repeat("é", 127) + "a/work", true},
		{"Linux 256 byte two-byte parent", linux, "/" + strings.Repeat("é", 128) + "/work", false},
		{"Linux 150 two-byte characters (300 bytes)", linux, "/" + strings.Repeat("é", 150) + "/work", false},
		{"Linux 191 byte final component", linux, "/" + strings.Repeat("a", 255) + "/" + strings.Repeat("a", MaxWorkspaceFinalSegment), true},
		{"Linux 192 byte final component", linux, "/" + strings.Repeat("a", 255) + "/" + strings.Repeat("a", MaxWorkspaceFinalSegment+1), false},
	} {
		p := devProfile()
		p.GuestOS, p.BaseImage, p.WorkspacePath = tc.guest, tc.guest, tc.path
		err := Validate(p, 0)
		if tc.ok {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		if connect.CodeOf(err) != connect.CodeInvalidArgument || err == nil ||
			!strings.Contains(err.Error(), "invalid workspace_path") || !strings.Contains(err.Error(), "255 UTF-8 bytes") {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	// A macOS parent of 300 UTF-8 bytes (150 UTF-16 code units) keeps passing.
	// The Windows rule is covered by TestWorkspacePaths, because Validate
	// rejects Windows profiles unless the rules enable Windows guests.
	p := devProfile()
	p.GuestOS, p.BaseImage, p.WorkspacePath = macos, macos, "/"+strings.Repeat("é", 150)+"/work"
	if err := Validate(p, 0); err != nil {
		t.Errorf("macOS 300 byte parent: %v", err)
	}
}

// TestCodexVerifiedSubset: a verified Codex guest OS must be one for which
// the adapter has scripts.
func TestCodexVerifiedSubset(t *testing.T) {
	for _, g := range VerifiedCodexGuestOSes {
		if !slices.Contains(CodexCandidateGuestOSes, g) {
			t.Errorf("%v is verified but has no Codex scripts", g)
		}
	}
}

func TestWindowsGuestCheckedBeforeOtherFields(t *testing.T) {
	const want = "WINDOWS runner profiles are not supported yet"
	for name, mutate := range map[string]func(*Profile){
		"invalid name":        func(p *Profile) { p.Name = "Not Kebab" },
		"invalid kind":        func(p *Profile) { p.Kind = sandrunv1.WorkloadKind_WORKLOAD_KIND_UNSPECIFIED },
		"missing integration": func(p *Profile) { p.Kind = sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION },
	} {
		p := devProfile()
		p.GuestOS, p.BaseImage, p.WorkspacePath = windows, windows, `C:\work`
		mutate(p)
		err := Validate(p, 0)
		if connect.CodeOf(err) != connect.CodeInvalidArgument || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
		// The same defect surfaces once the rules accept the guest OS.
		if err := (Rules{WindowsGuests: true}).Validate(p, 0); err == nil || strings.Contains(err.Error(), want) {
			t.Errorf("%s with Windows guests enabled: %v", name, err)
		}
	}
}

func TestCheckGuestOS(t *testing.T) {
	if err := DefaultRules().CheckGuestOS(windows); err == nil || !strings.Contains(err.Error(), "Select LINUX or MACOS and a matching source.") {
		t.Errorf("WINDOWS under the production rules: %v", err)
	}
	for _, g := range []sandrunv1.GuestOs{linux, macos, sandrunv1.GuestOs_GUEST_OS_UNSPECIFIED} {
		if err := DefaultRules().CheckGuestOS(g); err != nil {
			t.Errorf("%v: %v", g, err)
		}
	}
	if err := (Rules{WindowsGuests: true}).CheckGuestOS(windows); err != nil {
		t.Errorf("WINDOWS with Windows guests enabled: %v", err)
	}
}
