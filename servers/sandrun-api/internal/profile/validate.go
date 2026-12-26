// SPDX-License-Identifier: FSL-1.1-ALv2

package profile

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/ownsand/validate"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/integration"
)

// Rules of the Runner profiles table of the contract.
const (
	maxNameLength     = 40
	MaxQueueWait      = 24 * time.Hour
	MaxCodexQueueWait = 5 * time.Minute
	MaxWarmCount      = 10
	maxWorkspacePath  = 1024
	// workspaceSiblingSuffix is the length in bytes of the longest sibling
	// suffix that sync and download append to the workspace path,
	// `.sandrun-sync-<uuid>.replace-alias`.
	workspaceSiblingSuffix = 64
	// MaxWorkspaceFinalSegment is the largest final segment of a workspace
	// path in UTF-8 bytes: 255 bytes (the file name limit of the guest
	// filesystems) minus the longest sibling suffix that sync and download
	// append. Keep it in sync with workspaceFinalSegmentLimit in
	// go/sandrun/guest.go.
	MaxWorkspaceFinalSegment = 255 - workspaceSiblingSuffix
	// MaxMacOSWorkspacePath is the largest macOS workspace path in UTF-8
	// bytes. The macOS guest looks a path up in a buffer of PATH_MAX (1,024)
	// bytes that includes the terminating NUL, and an ordinary lookup fails
	// with ENAMETOOLONG on a longer path. Sync reads the sibling files
	// `<workspace_path>.sandrun-sync.json` and
	// `<workspace_path>.sandrun-sync-<uuid>.replace-alias` unchanged, so the
	// workspace leaves room for the longest sibling suffix and the NUL:
	// 1,024 - 64 - 1 = 959. Linux and Windows keep the total limit of 1,024
	// bytes. Keep it equal to MAX_MACOS_WORKSPACE_PATH_BYTES in
	// apps/sandrun/src/forms.ts.
	MaxMacOSWorkspacePath = maxWorkspacePath - workspaceSiblingSuffix - 1
	// MaxMacOSWorkspaceParentSegment is the largest non-final component of a
	// macOS workspace path in UTF-16 code units. `mkdir -p` fails with
	// ENAMETOOLONG on a longer component after the request is dispatched, so
	// the profile rejects it when it is saved. The limit counts UTF-16 code
	// units, not UTF-8 bytes or code points: a native check on APFS (macOS
	// 27.2.1) accepted 255 and rejected 256 ASCII, 2-byte and 3-byte
	// characters, accepted 127 and rejected 128 characters outside the Basic
	// Multilingual Plane (254 and 256 units), and the same holds for
	// decomposed accents. That equals the documented name limit of HFS+ and
	// APFS. Keep it equal to MAX_MACOS_WORKSPACE_PARENT_SEGMENT_UTF16_UNITS
	// in apps/sandrun/src/forms.ts.
	MaxMacOSWorkspaceParentSegment = 255
	// MaxLinuxWorkspaceParentSegment is the largest non-final component of a
	// Linux workspace path in UTF-8 bytes. The Linux base image uses ext4,
	// which limits a file name to 255 bytes, so `mkdir -p` fails with
	// ENAMETOOLONG on a longer component after the request is dispatched. The
	// profile rejects it when it is saved. Keep it equal to
	// MAX_LINUX_WORKSPACE_PARENT_SEGMENT_BYTES in apps/sandrun/src/forms.ts.
	MaxLinuxWorkspaceParentSegment       = 255
	maxVCPUCount                         = 1024
	maxMemoryMiB                   int64 = 16 << 20
	maxDiskGiB                     int64 = 1 << 20
)

var namePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// VerifiedCodexGuestOSes are the guest OSes on which `codex exec-server`
// was verified on real devices. OpenAI documents no host OS for it, and
// the contract lets SandRun accept only verified guest OSes. Interim rule
// (recorded in the contract): the Codex adapter exists and installs and
// starts the executor on Linux and macOS guests, but it was verified only
// against fakes, so no guest OS is verified yet and an AGENT_SESSION
// profile of an OPENAI_CODEX integration is rejected for every guest OS.
//
// How an acceptance run adds a verified guest OS: run a build of sandrun-api
// whose layers accept the guest OS under test (layers.Options.
// CodexGuestOSes, which the in-process tests also use, or a local change
// of this list), and run the full Codex session lifecycle on a real
// device of that guest OS. When it passes, add the guest OS here (only
// CodexCandidateGuestOSes can pass) and record it with the run in the
// OpenAI Codex section of the contract, in the same change.
var VerifiedCodexGuestOSes = []sandrunv1.GuestOs{}

// CodexCandidateGuestOSes are the guest OSes for which the Codex adapter
// has install and start scripts (POSIX shell). Windows has none: the
// adapter fails the preparation of a Windows guest.
var CodexCandidateGuestOSes = []sandrunv1.GuestOs{sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS}

// Rules are the validation inputs that a deployment or a test can change.
type Rules struct {
	// CodexGuestOSes are the guest OSes that OPENAI_CODEX profiles may use.
	CodexGuestOSes []sandrunv1.GuestOs
	// WindowsGuests accepts WINDOWS runner profiles and lets them route work.
	//
	// Workaround: OwnSand creates Windows guests only with NONE networking,
	// but SandRun requires OUTBOUND for every runner, so a Windows runner
	// can never start. The production rules leave this false: Create and
	// Update reject WINDOWS profiles, and the work layers refuse to route
	// work to, or to create warm runners for, a profile that an earlier
	// release saved. Only in-process tests that exercise Windows guest
	// behavior against a fake OwnSand set it. Remove this field and the
	// guards that read it when OwnSand supports Windows with OUTBOUND
	// networking and SandRun accepts a native Windows run.
	WindowsGuests bool
}

// windowsGuestUnsupported explains why the production rules reject WINDOWS.
const windowsGuestUnsupported = "WINDOWS runner profiles are not supported yet: OwnSand Windows guests require NONE networking, but SandRun requires OUTBOUND"

// GuestOSSupported reports whether the rules let a runner profile use the
// guest OS.
func (r Rules) GuestOSSupported(g sandrunv1.GuestOs) bool {
	return g != sandrunv1.GuestOs_GUEST_OS_WINDOWS || r.WindowsGuests
}

// CheckGuestOS rejects a guest OS that the rules do not support. Callers run
// it before any other check of a save, so a legacy WINDOWS profile always
// gets the guest OS guidance instead of an error about an unrelated field.
// It accepts every other value, including UNSPECIFIED, which Validate reports.
func (r Rules) CheckGuestOS(g sandrunv1.GuestOs) error {
	if !r.GuestOSSupported(g) {
		return api.ErrInvalidf("invalid guest_os: %s. Select LINUX or MACOS and a matching source.", windowsGuestUnsupported)
	}
	return nil
}

// UnsupportedGuestOSes returns the guest OSes that the rules reject. The
// dispatcher and the admission queries use it to find legacy profiles.
func (r Rules) UnsupportedGuestOSes() []sandrunv1.GuestOs {
	if r.WindowsGuests {
		return nil
	}
	return []sandrunv1.GuestOs{sandrunv1.GuestOs_GUEST_OS_WINDOWS}
}

// DefaultRules returns the production rules.
func DefaultRules() Rules { return Rules{CodexGuestOSes: VerifiedCodexGuestOSes} }

// AgentGuestOSes returns the guest OSes that an AGENT_SESSION profile of a
// vendor may use (the Agent integrations table of the contract), with the
// production rules.
//
// Cursor and Devin workers run on Linux, macOS and Windows. Devin has no
// worker binary for macOS on x64 and Windows on arm64; a profile cannot
// select those, because the OwnSand guest architecture is the device
// architecture, OwnSand runs macOS guests on Apple silicon only and builds
// Windows images with an amd64 guest helper only. The Devin Prepare step
// still checks the guest architecture and fails clearly.
func AgentGuestOSes(vendor sandrunv1.AgentVendor) []sandrunv1.GuestOs {
	return DefaultRules().AgentGuestOSes(vendor)
}

// AgentGuestOSes returns the guest OSes of a vendor under the rules.
func (r Rules) AgentGuestOSes(vendor sandrunv1.AgentVendor) []sandrunv1.GuestOs {
	all := []sandrunv1.GuestOs{sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS, sandrunv1.GuestOs_GUEST_OS_WINDOWS}
	switch vendor {
	case sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR, sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN:
		return all
	case sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX:
		return r.CodexGuestOSes
	}
	return nil
}

// DefaultPriority is the priority of a new profile without one.
func DefaultPriority(kind sandrunv1.WorkloadKind) sandrunv1.Priority {
	if kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB {
		return sandrunv1.Priority_PRIORITY_HIGH
	}
	return sandrunv1.Priority_PRIORITY_NORMAL
}

// utf16Len returns the length of s in UTF-16 code units, the unit in which
// HFS+ and APFS limit a file name component.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += len(utf16.AppendRune(nil, r))
	}
	return n
}

// ValidWorkspacePath reports whether path is an absolute guest path in the
// syntax of guest: `/...` for Linux and macOS, `X:\...` for Windows. The
// path has no `.` or `..` segment, no empty segment and no trailing
// separator, because sync keeps its manifest and lock next to the workspace
// (`<workspace_path>.sandrun-sync.json`). The final segment has at most
// MaxWorkspaceFinalSegment UTF-8 bytes, so that those sibling names fit the
// file name limit of the guest filesystem. On macOS every earlier segment
// also has at most MaxMacOSWorkspaceParentSegment UTF-16 code units, because
// the dev session preparation creates the workspace with `mkdir -p` and APFS
// rejects a longer name. On Linux every earlier segment has at most
// MaxLinuxWorkspaceParentSegment UTF-8 bytes, because ext4 rejects a longer
// name. Windows keeps only the total limit for earlier segments, and its path
// segments also exclude reserved device names. The whole path has at most
// maxWorkspacePath UTF-8 bytes, and on macOS at most MaxMacOSWorkspacePath, so
// that the sibling names fit the pathname limit of the guest.
func ValidWorkspacePath(guest sandrunv1.GuestOs, path string) bool {
	if path == "" || len(path) > workspacePathLimit(guest) || !utf8.ValidString(path) {
		return false
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	var sep string
	var rest string
	switch guest {
	case sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS:
		if path[0] != '/' {
			return false
		}
		sep, rest = "/", path[1:]
	case sandrunv1.GuestOs_GUEST_OS_WINDOWS:
		if len(path) < 4 || !isLetter(path[0]) || path[1] != ':' || path[2] != '\\' {
			return false
		}
		sep, rest = `\`, path[3:]
		if strings.ContainsAny(rest, `/:*?"<>|`) {
			return false
		}
	default:
		return false
	}
	if rest == "" {
		return false
	}
	segments := strings.Split(rest, sep)
	if len(segments[len(segments)-1]) > MaxWorkspaceFinalSegment {
		return false
	}
	for i, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		if guest == sandrunv1.GuestOs_GUEST_OS_MACOS && i < len(segments)-1 && utf16Len(seg) > MaxMacOSWorkspaceParentSegment {
			return false
		}
		if guest == sandrunv1.GuestOs_GUEST_OS_LINUX && i < len(segments)-1 && len(seg) > MaxLinuxWorkspaceParentSegment {
			return false
		}
		if guest == sandrunv1.GuestOs_GUEST_OS_WINDOWS && (strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") || isWindowsDeviceName(seg)) {
			return false
		}
	}
	return true
}

// workspacePathLimit is the largest workspace path of guest in UTF-8 bytes.
func workspacePathLimit(guest sandrunv1.GuestOs) int {
	if guest == sandrunv1.GuestOs_GUEST_OS_MACOS {
		return MaxMacOSWorkspacePath
	}
	return maxWorkspacePath
}

// isWindowsDeviceName applies the same basename rule as the SandRun Go SDK's
// file sync validation. Windows reserves these names even with an extension.
func isWindowsDeviceName(segment string) bool {
	base, _, _ := strings.Cut(segment, ".")
	switch strings.ToUpper(strings.TrimRight(base, " ")) {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "COM¹", "COM²", "COM³",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9", "LPT¹", "LPT²", "LPT³":
		return true
	}
	return false
}

func isLetter(c byte) bool { return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }

// Validate checks every field of p against the Runner profiles table.
// vendor is the vendor of the profile's agent integration (UNSPECIFIED for
// the other kinds). It does not check the OwnSand template, which needs an
// OwnSand call (Profiles.checkTemplate). It uses the production rules.
func Validate(p *Profile, vendor sandrunv1.AgentVendor) error {
	return DefaultRules().Validate(p, vendor)
}

// Validate checks p under the rules.
func (rules Rules) Validate(p *Profile, vendor sandrunv1.AgentVendor) error {
	if err := rules.CheckGuestOS(p.GuestOS); err != nil {
		return err
	}
	if len(p.Name) == 0 || len(p.Name) > maxNameLength || !namePattern.MatchString(p.Name) {
		return api.ErrInvalidf("invalid name: must be lowercase kebab-case, 1 to %d characters", maxNameLength)
	}
	switch p.Kind {
	case sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION, sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION:
	default:
		return api.ErrInvalidf("invalid workload_kind: must be GITHUB_JOB, AGENT_SESSION or DEV_SESSION")
	}
	switch p.GuestOS {
	case sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS, sandrunv1.GuestOs_GUEST_OS_WINDOWS:
	default:
		return api.ErrInvalidf("invalid guest_os: must be LINUX, MACOS or WINDOWS")
	}
	if p.Kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION {
		if p.AgentIntegrationID == "" {
			return api.ErrInvalidf("invalid agent_integration_id: is required for AGENT_SESSION")
		}
		if integration.Retired(vendor) {
			return api.ErrInvalidf("invalid agent_integration_id: SandRun no longer runs Claude Code sessions")
		}
		if !slices.Contains(rules.AgentGuestOSes(vendor), p.GuestOS) {
			if vendor == sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX {
				if len(rules.CodexGuestOSes) == 0 {
					return api.ErrInvalidf("invalid guest_os: no guest OS is verified for OPENAI_CODEX yet")
				}
				return api.ErrInvalidf("invalid guest_os: %s is not verified for OPENAI_CODEX", p.GuestOS)
			}
			return api.ErrInvalidf("invalid guest_os: %s does not support %s", vendor, p.GuestOS)
		}
	} else if p.AgentIntegrationID != "" {
		return api.ErrInvalidf("invalid agent_integration_id: must be absent for %s", p.Kind)
	}
	if p.Kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION {
		if !ValidWorkspacePath(p.GuestOS, p.WorkspacePath) {
			if p.GuestOS == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
				return api.ErrInvalidf("invalid workspace_path: must be an absolute Windows path without reserved device names or a trailing separator, and its final segment has at most %d bytes", MaxWorkspaceFinalSegment)
			}
			if p.GuestOS == sandrunv1.GuestOs_GUEST_OS_MACOS {
				return api.ErrInvalidf("invalid workspace_path: must be an absolute %s path without a trailing separator, at most %d UTF-8 bytes in total, its final segment has at most %d bytes and every earlier segment has at most %d UTF-16 code units", p.GuestOS, MaxMacOSWorkspacePath, MaxWorkspaceFinalSegment, MaxMacOSWorkspaceParentSegment)
			}
			if p.GuestOS == sandrunv1.GuestOs_GUEST_OS_LINUX {
				return api.ErrInvalidf("invalid workspace_path: must be an absolute %s path without a trailing separator, its final segment has at most %d bytes and every earlier segment has at most %d UTF-8 bytes", p.GuestOS, MaxWorkspaceFinalSegment, MaxLinuxWorkspaceParentSegment)
			}
			return api.ErrInvalidf("invalid workspace_path: must be an absolute %s path without a trailing separator, and its final segment has at most %d bytes", p.GuestOS, MaxWorkspaceFinalSegment)
		}
	} else if p.WorkspacePath != "" {
		return api.ErrInvalidf("invalid workspace_path: must be absent for %s", p.Kind)
	}
	switch {
	case p.BaseImage != sandrunv1.GuestOs_GUEST_OS_UNSPECIFIED && p.TemplateID != "":
		return api.ErrInvalidf("invalid source: set exactly one of base_image and ownsand_template_id")
	case p.BaseImage != sandrunv1.GuestOs_GUEST_OS_UNSPECIFIED:
		if p.BaseImage != p.GuestOS {
			return api.ErrInvalidf("invalid source.base_image: must be the base image of guest_os")
		}
	case p.TemplateID != "":
		if _, err := api.NormalizeID("ownsand_template_id", p.TemplateID); err != nil {
			return err
		}
	default:
		return api.ErrInvalidf("invalid source: base_image or ownsand_template_id is required")
	}
	r := p.Resources
	switch {
	case r.VCPUCount <= 0:
		return api.ErrInvalidf("invalid resources.vcpu_count: must be greater than zero")
	case r.VCPUCount > maxVCPUCount:
		return api.ErrInvalidf("invalid resources.vcpu_count: must be at most %d", maxVCPUCount)
	case r.MemoryMiB <= 0:
		return api.ErrInvalidf("invalid resources.memory_mib: must be greater than zero")
	case r.MemoryMiB > maxMemoryMiB:
		return api.ErrInvalidf("invalid resources.memory_mib: must be at most %d", maxMemoryMiB)
	case r.DiskGiB <= 0:
		return api.ErrInvalidf("invalid resources.disk_gib: must be greater than zero")
	case r.DiskGiB > maxDiskGiB:
		return api.ErrInvalidf("invalid resources.disk_gib: must be at most %d", maxDiskGiB)
	}
	if p.NetworkMode != sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		return api.ErrInvalidf("invalid network_mode: must be OUTBOUND")
	}
	if p.MaxTTL == 0 && p.Kind != sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION {
		return api.ErrInvalidf("invalid max_ttl: is required")
	}
	if err := validate.TTL(durationpb.New(p.IdleTTL), p.maxTTLProto()); err != nil {
		return api.ErrInvalidf("invalid ttl: %v", err)
	}
	switch p.Priority {
	case sandrunv1.Priority_PRIORITY_HIGH, sandrunv1.Priority_PRIORITY_NORMAL, sandrunv1.Priority_PRIORITY_LOW:
	default:
		return api.ErrInvalidf("invalid priority: must be HIGH, NORMAL or LOW")
	}
	maxWait := MaxQueueWait
	if vendor == sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX {
		maxWait = MaxCodexQueueWait
	}
	if p.MaxQueueWait <= 0 || p.MaxQueueWait > maxWait {
		return api.ErrInvalidf("invalid max_queue_wait: must be greater than zero and at most %s", maxWait)
	}
	if p.WarmCount < 0 || p.WarmCount > MaxWarmCount {
		return api.ErrInvalidf("invalid warm_count: must be 0 to %d", MaxWarmCount)
	}
	return nil
}
