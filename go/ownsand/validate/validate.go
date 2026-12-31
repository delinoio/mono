// SPDX-License-Identifier: Apache-2.0

// Package validate holds the request rules that the OwnSand control plane,
// the device agent and the SDKs check the same way: exec request size,
// labels, TTLs, resources, device limits, network mode, sandbox source and
// page size. Every failure is an *Error with the INVALID_ARGUMENT code; its
// message names the field and the rule and never contains the field value,
// because values can be sandbox content or labels, which components never
// log. The owning contracts are docs/protos-ownsand-api-contract.md and
// docs/servers-ownsand-api-foundation.md.
package validate

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Limits of the public API.
const (
	// MaxExecFieldsSize bounds the encoded command, env and
	// working_directory of one ExecRequest together.
	MaxExecFieldsSize = 256 << 10
	// MaxLabels is the largest number of labels of a sandbox.
	MaxLabels = 32
	// MaxLabelKeySize and MaxLabelValueSize are byte limits.
	MaxLabelKeySize   = 63
	MaxLabelValueSize = 255
	// MaxDiskGiB is the largest resources.disk_gib. The control plane and the
	// device agent convert disk_gib to a byte count in a signed 64-bit
	// integer (disk_gib << 30), so a larger value would wrap to a negative or
	// smaller size.
	MaxDiskGiB int64 = math.MaxInt64 >> 30
	// MaxHyperVLinuxDiskGiB is the largest disk_gib of a Linux guest on a
	// Windows (Hyper-V) host: Hyper-V attaches a fixed VHD of at most 2040
	// GiB. The scheduler skips Windows hosts above it, and the Windows agent
	// rejects the spec before it allocates a disk.
	MaxHyperVLinuxDiskGiB int64 = 2040
	// MaxHyperVWindowsDiskGiB is the largest disk_gib of a Windows guest on a
	// Windows (Hyper-V) host: a VHDX virtual disk holds at most 64 TB
	// (2^46 bytes, 65536 GiB; MS-VHDX section 2.6.2.2). The scheduler skips
	// Windows hosts above it, and the Windows agent rejects the spec before it
	// copies or grows a disk.
	MaxHyperVWindowsDiskGiB int64 = 64 << 10
	// MaxTTL is the largest max_ttl, and the largest idle_ttl of a sandbox
	// without max_ttl (exactly 7 days is valid).
	MaxTTL = 7 * 24 * time.Hour
	// DefaultPageSize and MaxPageSize apply to every list RPC.
	DefaultPageSize int32 = 50
	MaxPageSize     int32 = 200
	// vCPU overcommit percentage range and step.
	MinVCPUOvercommitPercent  int32 = 100
	MaxVCPUOvercommitPercent  int32 = 400
	VCPUOvercommitPercentStep int32 = 25
	// MaxEnrollmentTokenTTL is the longest enrollment token lifetime.
	MaxEnrollmentTokenTTL = 24 * time.Hour
)

// Error is a validation failure. Code is always INVALID_ARGUMENT.
type Error struct {
	// Field is the request field path, for example `resources.vcpu_count`.
	Field string
	// Rule describes the broken rule without the field value.
	Rule string
}

func (e *Error) Error() string {
	return fmt.Sprintf("invalid %s: %s", e.Field, e.Rule)
}

// Code returns INVALID_ARGUMENT.
func (e *Error) Code() ownsandv1.ErrorCode {
	return ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT
}

// Detail returns the ErrorDetail of an error frame.
func (e *Error) Detail() *ownsandv1.ErrorDetail {
	return &ownsandv1.ErrorDetail{Code: e.Code(), Message: e.Error()}
}

func fail(field, rule string, args ...any) error {
	return &Error{Field: field, Rule: fmt.Sprintf(rule, args...)}
}

// IsValidationError reports whether err is an *Error.
func IsValidationError(err error) bool {
	var e *Error
	return errors.As(err, &e)
}

// UUIDv7 checks that value is a canonical UUID v7.
func UUIDv7(field, value string) error {
	if value == "" {
		return fail(field, "is required")
	}
	if !uuidv7.Valid(value) {
		return fail(field, "must be a canonical UUID v7")
	}
	return nil
}

// ExecID checks that value is a canonical UUID v7 in the lowercase text form
// that uuidv7.UUID.String returns. uuidv7.Parse accepts either hex case, but
// the agent and the relay grant compare exec IDs as raw text, so two
// spellings of one UUID would be two different execs. The rule applies to
// exec_id of ExecRequest and AttachExecRequest and to operation_id of the
// EXEC and ATTACH_EXEC relay grants; other UUID fields keep the case
// tolerant UUIDv7 check.
func ExecID(field, value string) error {
	if err := UUIDv7(field, value); err != nil {
		return err
	}
	if value != strings.ToLower(value) {
		return fail(field, "must be a canonical lowercase UUID v7")
	}
	return nil
}

// ExecFieldsSize returns the encoded size of the command, env and
// working_directory fields of req.
func ExecFieldsSize(req *ownsandv1.ExecRequest) int {
	return proto.Size(&ownsandv1.ExecRequest{
		Command:          req.GetCommand(),
		Env:              req.GetEnv(),
		WorkingDirectory: req.GetWorkingDirectory(),
	})
}

// ExecRequest checks an exec request before it is framed (SDK, control
// plane) and again after it is decoded (agent): the IDs, a non-empty command
// whose first element is not empty, valid UTF-8 in every command element, env
// key and value and in working_directory, the 256 KiB limit of the encoded
// command, env and working_directory, a non-negative valid timeout and a
// 32-byte binding salt. exec_id must be lowercase (see ExecID). It does not
// check the admission window of exec_id; the agent does that with
// datapath.CheckOperationID.
func ExecRequest(req *ownsandv1.ExecRequest) error {
	if err := UUIDv7("organization_id", req.GetOrganizationId()); err != nil {
		return err
	}
	if err := UUIDv7("sandbox_id", req.GetSandboxId()); err != nil {
		return err
	}
	if err := ExecID("exec_id", req.GetExecId()); err != nil {
		return err
	}
	if len(req.GetCommand()) == 0 || req.GetCommand()[0] == "" {
		return fail("command", "needs a program as its first element")
	}
	// Protobuf strings must be valid UTF-8, so marshaling invalid text would
	// fail later, after transport selection. The messages name the field and
	// the rule only: command, env and working_directory can carry secrets.
	for _, arg := range req.GetCommand() {
		if !utf8.ValidString(arg) {
			return fail("command", "every element must be valid UTF-8")
		}
	}
	for key, value := range req.GetEnv() {
		if !utf8.ValidString(key) {
			return fail("env", "every key must be valid UTF-8")
		}
		if !utf8.ValidString(value) {
			return fail("env", "every value must be valid UTF-8")
		}
	}
	if !utf8.ValidString(req.GetWorkingDirectory()) {
		return fail("working_directory", "must be valid UTF-8")
	}
	if size := ExecFieldsSize(req); size > MaxExecFieldsSize {
		return fail("command", "command, env and working_directory encode to %d bytes, more than %d", size, MaxExecFieldsSize)
	}
	if timeout := req.GetTimeout(); timeout != nil {
		if err := timeout.CheckValid(); err != nil {
			return fail("timeout", "is not a valid duration")
		}
		if timeout.AsDuration() < 0 {
			return fail("timeout", "must not be negative")
		}
	}
	return BindingSalt(req.GetBindingSalt())
}

// BindingSalt checks that salt has relaybinding.SaltSize bytes.
func BindingSalt(salt []byte) error {
	if len(salt) != relaybinding.SaltSize {
		return fail("binding_salt", "must be %d bytes", relaybinding.SaltSize)
	}
	return nil
}

// AttachExecRequest checks the IDs and offsets of an exec attach request.
func AttachExecRequest(req *ownsandv1.AttachExecRequest) error {
	if err := UUIDv7("organization_id", req.GetOrganizationId()); err != nil {
		return err
	}
	if err := UUIDv7("sandbox_id", req.GetSandboxId()); err != nil {
		return err
	}
	if err := ExecID("exec_id", req.GetExecId()); err != nil {
		return err
	}
	if req.GetStdoutOffset() < 0 {
		return fail("stdout_offset", "must not be negative")
	}
	if req.GetStderrOffset() < 0 {
		return fail("stderr_offset", "must not be negative")
	}
	return nil
}

// ReadFileRequest checks a file read request. Every call carries the path
// and the salt.
func ReadFileRequest(req *ownsandv1.ReadFileRequest) error {
	if err := UUIDv7("organization_id", req.GetOrganizationId()); err != nil {
		return err
	}
	if err := UUIDv7("sandbox_id", req.GetSandboxId()); err != nil {
		return err
	}
	if err := UUIDv7("read_id", req.GetReadId()); err != nil {
		return err
	}
	if err := GuestPath(req.GetPath()); err != nil {
		return err
	}
	if req.GetOffset() < 0 {
		return fail("offset", "must not be negative")
	}
	return BindingSalt(req.GetBindingSalt())
}

// WriteFileRequest checks one WriteFile call. first is true for the first
// call of a write_id, which must carry the path and the salt; later calls
// may omit them, but a call that carries them is checked.
func WriteFileRequest(req *ownsandv1.WriteFileRequest, first bool) error {
	if err := UUIDv7("organization_id", req.GetOrganizationId()); err != nil {
		return err
	}
	if err := UUIDv7("sandbox_id", req.GetSandboxId()); err != nil {
		return err
	}
	if err := UUIDv7("write_id", req.GetWriteId()); err != nil {
		return err
	}
	if first || req.GetPath() != "" || len(req.GetBindingSalt()) > 0 {
		if err := GuestPath(req.GetPath()); err != nil {
			return err
		}
		if err := BindingSalt(req.GetBindingSalt()); err != nil {
			return err
		}
	}
	if req.GetOffset() < 0 {
		return fail("offset", "must not be negative")
	}
	if len(req.GetData()) > datapath.MaxFileChunkSize {
		return fail("data", "must not exceed %d bytes", datapath.MaxFileChunkSize)
	}
	if finish := req.GetFinish(); finish != nil {
		if finish.GetSizeBytes() < 0 {
			return fail("finish.size_bytes", "must not be negative")
		}
		if finish.GetMode() > 0o7777 {
			return fail("finish.mode", "must be at most 07777")
		}
	}
	return nil
}

// GuestPath checks that a path is valid UTF-8 and absolute on a supported
// guest OS. The guest helper applies the rules of its own OS.
func GuestPath(path string) error {
	if path == "" {
		return fail("path", "is required")
	}
	if !utf8.ValidString(path) {
		return fail("path", "must be valid UTF-8")
	}
	if !isAbsoluteGuestPath(path) {
		return fail("path", "must be an absolute guest path")
	}
	return nil
}

// isAbsoluteGuestPath reports whether path is absolute for either guest OS:
// a POSIX path, a Windows drive path (`C:\` or `C:/`), a UNC path that starts
// with two separators (mixed separators allowed) or a root local device path
// with a rooted suffix (`\??\C:\`). A single leading backslash (`\file.txt`) is
// root-relative on Windows, not absolute, so it is rejected.
func isAbsoluteGuestPath(path string) bool {
	if path[0] == '/' {
		return true
	}
	if path[0] == '\\' {
		if rest, ok := strings.CutPrefix(path, `\??\`); ok {
			return hasRootedSuffix(rest)
		}
		return len(path) >= 2 && (path[1] == '\\' || path[1] == '/')
	}
	// A Windows drive path such as `C:\` or `C:/`.
	return len(path) >= 3 && isLetter(path[0]) && path[1] == ':' && (path[2] == '\\' || path[2] == '/')
}

// hasRootedSuffix reports whether rest, the part of a root local device path
// after `\??\`, has a separator after the volume. The volume is the first
// component (`C:`), or `UNC` with a non-empty host and a non-empty share. A path
// that is all volume, such as `\??\foo`, is not absolute for the Windows guest.
func hasRootedSuffix(rest string) bool {
	// Windows accepts both separators. Four parts keep `UNC`, the host, the
	// share and the suffix after the share apart, including empty ones.
	parts := strings.SplitN(strings.ReplaceAll(rest, "/", `\`), `\`, 4)
	if strings.EqualFold(parts[0], "UNC") {
		return len(parts) == 4 && parts[1] != "" && parts[2] != ""
	}
	return len(parts) > 1
}

func isLetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// NoNUL checks that value holds no U+0000 character. U+0000 is valid UTF-8
// and passes protobuf, but PostgreSQL text and jsonb values cannot store it,
// so a request that carries one would fail inside its transaction as an
// internal error. Rejecting it up front gives the caller invalid_argument.
// Every other control character stays valid. The error names the field and
// never contains the value.
func NoNUL(field, value string) error {
	if hasNUL(value) {
		return fail(field, "must not contain a NUL byte")
	}
	return nil
}

func hasNUL(value string) bool { return strings.IndexByte(value, 0) >= 0 }

// Labels checks the label limits: at most 32 entries, keys of 1 to 63
// bytes and values of at most 255 bytes, all of them valid UTF-8 and none of
// them with a NUL byte (see NoNUL). Protobuf strings must be valid UTF-8, so
// marshaling an invalid label would fail later as an internal error. The
// errors name the field and the rule only: labels must not hold secrets, but
// the validator never echoes them.
func Labels(labels map[string]string) error {
	if len(labels) > MaxLabels {
		return fail("labels", "must have at most %d entries", MaxLabels)
	}
	for key, value := range labels {
		if key == "" {
			return fail("labels", "keys must not be empty")
		}
		if len(key) > MaxLabelKeySize {
			return fail("labels", "keys must be at most %d bytes", MaxLabelKeySize)
		}
		if len(value) > MaxLabelValueSize {
			return fail("labels", "values must be at most %d bytes", MaxLabelValueSize)
		}
		if !utf8.ValidString(key) {
			return fail("labels", "keys must be valid UTF-8")
		}
		if !utf8.ValidString(value) {
			return fail("labels", "values must be valid UTF-8")
		}
		if hasNUL(key) {
			return fail("labels", "keys must not contain a NUL byte")
		}
		if hasNUL(value) {
			return fail("labels", "values must not contain a NUL byte")
		}
	}
	return nil
}

// TTL checks idle_ttl and max_ttl. idle_ttl is required and greater than
// zero. A present max_ttl is greater than zero, at most 7 days and not less
// than idle_ttl. A nil max_ttl means that the sandbox has no maximum lifetime;
// idle_ttl is then at most 7 days.
func TTL(idle, maxTTL *durationpb.Duration) error {
	if idle == nil {
		return fail("idle_ttl", "is required")
	}
	if idle.CheckValid() != nil || idle.AsDuration() <= 0 {
		return fail("idle_ttl", "must be greater than zero")
	}
	if maxTTL == nil {
		if idle.AsDuration() > MaxTTL {
			return fail("idle_ttl", "must be at most 7 days without max_ttl")
		}
		return nil
	}
	if maxTTL.CheckValid() != nil || maxTTL.AsDuration() <= 0 {
		return fail("max_ttl", "must be greater than zero")
	}
	if maxTTL.AsDuration() > MaxTTL {
		return fail("max_ttl", "must be at most 7 days")
	}
	if idle.AsDuration() > maxTTL.AsDuration() {
		return fail("idle_ttl", "must not be greater than max_ttl")
	}
	return nil
}

// Resources checks that vcpu_count, memory_mib and disk_gib are present and
// greater than zero, and that disk_gib is at most MaxDiskGiB so that its byte
// count fits in a signed 64-bit integer.
func Resources(r *ownsandv1.Resources) error {
	if r == nil {
		return fail("resources", "is required")
	}
	if r.GetVcpuCount() <= 0 {
		return fail("resources.vcpu_count", "must be greater than zero")
	}
	if r.GetMemoryMib() <= 0 {
		return fail("resources.memory_mib", "must be greater than zero")
	}
	if r.GetDiskGib() <= 0 {
		return fail("resources.disk_gib", "must be greater than zero")
	}
	if r.GetDiskGib() > MaxDiskGiB {
		return fail("resources.disk_gib", "must be at most %d", MaxDiskGiB)
	}
	return nil
}

// SandboxSource checks that exactly one source is set and that it is valid.
func SandboxSource(s *ownsandv1.SandboxSource) error {
	const sourceRequired = "exactly one of base_image, snapshot_id or template_id is required"
	// A type switch matches a typed nil wrapper pointer, so each case rejects
	// nil before it dereferences the wrapper.
	switch src := s.GetSource().(type) {
	case *ownsandv1.SandboxSource_BaseImage:
		if src == nil {
			return fail("source", sourceRequired)
		}
		if src.BaseImage == ownsandv1.BaseImage_BASE_IMAGE_UNSPECIFIED {
			return fail("source.base_image", "must not be unspecified")
		}
		if _, ok := ownsandv1.BaseImage_name[int32(src.BaseImage)]; !ok {
			return fail("source.base_image", "is unknown")
		}
		return nil
	case *ownsandv1.SandboxSource_SnapshotId:
		if src == nil {
			return fail("source", sourceRequired)
		}
		return UUIDv7("source.snapshot_id", src.SnapshotId)
	case *ownsandv1.SandboxSource_TemplateId:
		if src == nil {
			return fail("source", sourceRequired)
		}
		return UUIDv7("source.template_id", src.TemplateId)
	}
	return fail("source", sourceRequired)
}

// NetworkMode returns the network mode of a create request: OUTBOUND when
// network is absent, and an error when a present message has an
// unspecified or unknown mode.
func NetworkMode(network *ownsandv1.Network) (ownsandv1.NetworkMode, error) {
	if network == nil {
		return ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND, nil
	}
	switch mode := network.GetMode(); mode {
	case ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND, ownsandv1.NetworkMode_NETWORK_MODE_NONE:
		return mode, nil
	}
	return 0, fail("network.mode", "must be NETWORK_MODE_OUTBOUND or NETWORK_MODE_NONE")
}

// CreateSandboxRequest checks the fields of a create request that do not
// need storage: organization_id, idempotency_key, source, resources, TTLs,
// network and labels. Placement filters and the snapshot disk size need the
// control plane's records.
func CreateSandboxRequest(req *ownsandv1.CreateSandboxRequest) error {
	if err := UUIDv7("organization_id", req.GetOrganizationId()); err != nil {
		return err
	}
	if err := UUIDv7("idempotency_key", req.GetIdempotencyKey()); err != nil {
		return err
	}
	if err := SandboxSource(req.GetSource()); err != nil {
		return err
	}
	if err := Resources(req.GetResources()); err != nil {
		return err
	}
	if err := TTL(req.GetIdleTtl(), req.GetMaxTtl()); err != nil {
		return err
	}
	if _, ok := ownsandv1.SandboxPriority_name[int32(req.GetPriority())]; !ok {
		return fail("priority", "must be a defined sandbox priority")
	}
	if wait := req.GetMaxQueueWait(); wait != nil && (wait.CheckValid() != nil || wait.AsDuration() <= 0 || wait.AsDuration() > 24*time.Hour) {
		return fail("max_queue_wait", "must be greater than zero and at most 24 hours")
	}
	if _, err := NetworkMode(req.GetNetwork()); err != nil {
		return err
	}
	if err := Placement(req.GetPlacement()); err != nil {
		return err
	}
	return Labels(req.GetLabels())
}

// Placement validates optional device and platform filters.
func Placement(p *ownsandv1.Placement) error {
	if p != nil {
		if p.DeviceId != nil {
			if err := UUIDv7("placement.device_id", p.GetDeviceId()); err != nil {
				return err
			}
		}
		if p.HostOs != nil && p.GetHostOs() == ownsandv1.HostOs_HOST_OS_UNSPECIFIED {
			return fail("placement.host_os", "must not be unspecified when present")
		}
		if p.Arch != nil && p.GetArch() == ownsandv1.Arch_ARCH_UNSPECIFIED {
			return fail("placement.arch", "must not be unspecified when present")
		}
	}
	return nil
}

// DeviceLimitsInput checks the limits of a ReplaceDeviceLimits request. All
// four fields must be present (an explicit zero is present), in the order
// vcpu_count, memory_mib, disk_gib, vcpu_overcommit_percent; the first
// missing one fails with its field path, before any numeric rule. It then
// applies the numeric rules of DeviceLimits and returns the resolved limits.
func DeviceLimitsInput(l *ownsandv1.DeviceLimitsInput) (*ownsandv1.DeviceLimits, error) {
	return deviceLimitsInput(l, false)
}

// ReplaceDeviceLimitsInput validates the limits and their presence in the
// selected request mode. In preservation mode the returned limits contain
// only the capacities. The server must supply and validate the stored percentage.
func ReplaceDeviceLimitsInput(req *ownsandv1.ReplaceDeviceLimitsRequest) (*ownsandv1.DeviceLimits, error) {
	return deviceLimitsInput(req.GetLimits(), req.GetPreserveVcpuOvercommit())
}

func deviceLimitsInput(l *ownsandv1.DeviceLimitsInput, preserveOvercommit bool) (*ownsandv1.DeviceLimits, error) {
	if l == nil {
		return nil, fail("limits", "is required")
	}
	if l.VcpuCount == nil {
		return nil, fail("limits.vcpu_count", "is required")
	}
	if l.MemoryMib == nil {
		return nil, fail("limits.memory_mib", "is required")
	}
	if l.DiskGib == nil {
		return nil, fail("limits.disk_gib", "is required")
	}
	if preserveOvercommit {
		if l.VcpuOvercommitPercent != nil {
			return nil, fail("limits.vcpu_overcommit_percent", "must be omitted when preserve_vcpu_overcommit is true")
		}
	} else if l.VcpuOvercommitPercent == nil {
		return nil, fail("limits.vcpu_overcommit_percent", "is required")
	}
	limits := &ownsandv1.DeviceLimits{
		VcpuCount:             l.GetVcpuCount(),
		MemoryMib:             l.GetMemoryMib(),
		DiskGib:               l.GetDiskGib(),
		VcpuOvercommitPercent: l.GetVcpuOvercommitPercent(),
	}
	check := DeviceLimits
	if preserveOvercommit {
		check = deviceCapacityLimits
	}
	if err := check(limits); err != nil {
		return nil, err
	}
	return limits, nil
}

// DeviceLimits checks the resolved limits after the presence checks.
// vcpu_count, memory_mib and disk_gib must be nonnegative (zero
// makes the device ineligible for new sandboxes, like a new device), and
// vcpu_overcommit_percent is 100 to 400 in steps of 25.
func DeviceLimits(l *ownsandv1.DeviceLimits) error {
	if err := deviceCapacityLimits(l); err != nil {
		return err
	}
	p := l.GetVcpuOvercommitPercent()
	if p < MinVCPUOvercommitPercent || p > MaxVCPUOvercommitPercent || p%VCPUOvercommitPercentStep != 0 {
		return fail("limits.vcpu_overcommit_percent", "must be %d to %d in steps of %d", MinVCPUOvercommitPercent, MaxVCPUOvercommitPercent, VCPUOvercommitPercentStep)
	}
	return nil
}

func deviceCapacityLimits(l *ownsandv1.DeviceLimits) error {
	if l == nil {
		return fail("limits", "is required")
	}
	if l.GetVcpuCount() < 0 {
		return fail("limits.vcpu_count", "must not be negative")
	}
	if l.GetMemoryMib() < 0 {
		return fail("limits.memory_mib", "must not be negative")
	}
	if l.GetDiskGib() < 0 {
		return fail("limits.disk_gib", "must not be negative")
	}
	return nil
}

// EffectiveVCPULimit returns floor(vcpu_count * vcpu_overcommit_percent /
// 100), computed in 64-bit integers.
func EffectiveVCPULimit(l *ownsandv1.DeviceLimits) int64 {
	return int64(l.GetVcpuCount()) * int64(l.GetVcpuOvercommitPercent()) / 100
}

// EnrollmentTokenTTL checks that ttl is present, greater than zero and at
// most 24 hours.
func EnrollmentTokenTTL(ttl *durationpb.Duration) error {
	if ttl == nil {
		return fail("ttl", "is required")
	}
	if ttl.CheckValid() != nil || ttl.AsDuration() <= 0 {
		return fail("ttl", "must be greater than zero")
	}
	if ttl.AsDuration() > MaxEnrollmentTokenTTL {
		return fail("ttl", "must be at most 24 hours")
	}
	return nil
}

// PageSize returns the effective page size of a list request: 50 for 0,
// the value itself up to 200, and 200 for larger values. A negative value
// is invalid.
func PageSize(size int32) (int32, error) {
	switch {
	case size < 0:
		return 0, fail("page_size", "must not be negative")
	case size == 0:
		return DefaultPageSize, nil
	case size > MaxPageSize:
		return MaxPageSize, nil
	}
	return size, nil
}
