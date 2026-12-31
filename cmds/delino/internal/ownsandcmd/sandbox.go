// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/delinoio/mono/cmds/delino/internal/protoview"
	"github.com/delinoio/mono/cmds/delino/internal/term"
	ownsand "github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/go/ownsand/validate"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// multiFlag collects a repeated key=value flag.
type multiFlag struct {
	name string
	m    map[string]string
}

func (f *multiFlag) String() string { return "" }

func (f *multiFlag) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok || k == "" {
		return fmt.Errorf("--%s must be key=value", f.name)
	}
	if f.m == nil {
		f.m = map[string]string{}
	}
	f.m[k] = val
	return nil
}

func sandboxRows(ss []*ownsandv1.Sandbox) [][]string {
	var rows [][]string
	for _, s := range ss {
		state := protoview.EnumName(s.GetState())
		if s.LastKnownState != nil {
			state += " (" + protoview.EnumName(s.GetLastKnownState()) + ")"
		}
		if s.EndReason != nil {
			state += " (" + protoview.EnumName(s.GetEndReason()) + ")"
		}
		r := s.GetResources()
		rows = append(rows, []string{s.GetSandboxId(), state, protoview.EnumName(s.GetGuestOs()), s.GetDeviceId(),
			fmt.Sprintf("%d vCPU %d MiB %d GiB", r.GetVcpuCount(), r.GetMemoryMib(), r.GetDiskGib()), protoview.Time(s.GetCreateTime())})
	}
	return rows
}

// parseSandboxSpec shares source, resource, placement and lifetime flags
// between cold requests and warm pool configuration.
func (a *app) parseSandboxSpec(fs *flag.FlagSet, args []string, p *ownsand.CreateSandboxParams) error {
	image := fs.String("image", "", "base image: linux, macos or windows")
	snapshot := fs.String("snapshot", "", "source snapshot ID")
	template := fs.String("template", "", "source template ID")
	idle := fs.String("idle-ttl", "", "idle TTL, for example 30m (required)")
	maxTTL := fs.String("max-ttl", "", "maximum TTL, at most 7d; without it the sandbox has no maximum lifetime")
	vcpu := int32Var(fs, "vcpu", 0, "vCPU count (required)")
	memory := fs.Int64("memory", 0, "memory in MiB (required)")
	disk := fs.Int64("disk", 0, "disk in GiB (required)")
	device := nonEmptyStringVar(fs, "device", "device ID")
	hostOS := nonEmptyStringVar(fs, "os", "use only a device with this host OS: linux, macos or windows")
	arch := nonEmptyStringVar(fs, "arch", "use only a device with this architecture: amd64 or arm64")
	network := nonEmptyStringVar(fs, "network", "network mode: outbound (default) or none; Windows sources (--image windows, or a Windows-backed --snapshot or --template) require an explicit --network none")
	labels := &multiFlag{name: "label"}
	fs.Var(labels, "label", "label key=value (repeatable; never put secrets in labels)")
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	sources := 0
	*p = ownsand.CreateSandboxParams{Labels: labels.m, SnapshotID: *snapshot, TemplateID: *template, DeviceID: *device}
	for _, s := range []string{*image, *snapshot, *template} {
		if s != "" {
			sources++
		}
	}
	if sources != 1 {
		return usageErr("pass exactly one of --image, --snapshot and --template")
	}
	if *image != "" {
		img, err := parseImage(*image)
		if err != nil {
			return err
		}
		p.BaseImage = img
	}
	if *idle == "" {
		return usageErr("--idle-ttl is required; there is no default idle TTL")
	}
	// Only an absent flag means no maximum lifetime. An empty value, for example
	// from an unset shell variable, must not remove the limit.
	maxSet := false
	fs.Visit(func(f *flag.Flag) { maxSet = maxSet || f.Name == "max-ttl" })
	if maxSet && *maxTTL == "" {
		return usageErr("--max-ttl must not be empty; omit it for a sandbox without a maximum lifetime")
	}
	if *vcpu <= 0 || *memory <= 0 || *disk <= 0 {
		return usageErr("--vcpu, --memory (MiB) and --disk (GiB) are required and must be greater than zero")
	}
	var err error
	if p.IdleTTL, err = parseDuration("idle-ttl", *idle); err != nil {
		return err
	}
	if maxSet {
		if p.MaxTTL, err = parseDuration("max-ttl", *maxTTL); err != nil {
			return err
		}
		// The SDK reads a zero MaxTTL as no maximum lifetime.
		if p.MaxTTL <= 0 {
			return usageErr("--max-ttl must be greater than zero; omit it for a sandbox without a maximum lifetime")
		}
	}
	p.Resources = ownsand.Resources{VCPUCount: *vcpu, MemoryMiB: *memory, DiskGiB: *disk}
	if *hostOS != "" {
		v, err := parseHostOS(*hostOS)
		if err != nil {
			return err
		}
		p.HostOS = &v
	}
	if *arch != "" {
		v, err := parseArch(*arch)
		if err != nil {
			return err
		}
		p.Arch = &v
	}
	if *network != "" {
		if p.Network, err = parseNetwork(*network); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) sandboxCreate(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	priority := nonEmptyStringVar(fs, "priority", "queue priority: low, normal (default) or high")
	queueWait := nonEmptyStringVar(fs, "max-queue-wait", "wait for capacity for up to 24h (default: immediate placement only)")
	wait := fs.Bool("wait", true, "wait until the sandbox is running, paused, failed or deleted")
	var p ownsand.CreateSandboxParams
	if err := a.parseSandboxSpec(fs, args, &p); err != nil {
		return err
	}
	var err error
	switch *priority {
	case "":
	case "low":
		p.Priority = ownsandv1.SandboxPriority_SANDBOX_PRIORITY_LOW
	case "normal":
		p.Priority = ownsandv1.SandboxPriority_SANDBOX_PRIORITY_NORMAL
	case "high":
		p.Priority = ownsandv1.SandboxPriority_SANDBOX_PRIORITY_HIGH
	default:
		return usageErr("--priority must be low, normal or high")
	}
	if *queueWait != "" {
		if p.MaxQueueWait, err = parseDuration("max-queue-wait", *queueWait); err != nil {
			return err
		}
		if p.MaxQueueWait <= 0 || p.MaxQueueWait > 24*time.Hour {
			return usageErr("--max-queue-wait must be greater than zero and at most 24h")
		}
	}
	org, err := a.orgSetup()
	if err != nil {
		return err
	}
	p.OrganizationID = org
	sb, err := a.client.CreateSandbox(ctx, p)
	if err != nil {
		if isCallerInterrupt(ctx, err) {
			return &exitError{code: ExitInterrupted, msg: "interrupted"}
		}
		if validate.IsValidationError(err) {
			return usageErr("%v", err)
		}
		return err
	}
	info := sb.Info()
	// A create reply that is already FAILED or DELETED, as an idempotent replay
	// of an ended sandbox returns it, is final: waiting would only add a read
	// that can fail before the record is printed.
	if *wait && !ownsand.IsTerminal(info.GetState()) {
		fmt.Fprintf(a.env.Stderr, "Created sandbox %s; waiting until it is ready...\n", term.SafeText(sb.ID()))
		if info, err = sb.WaitStable(ctx); err != nil {
			if isCallerInterrupt(ctx, err) {
				return &exitError{code: ExitInterrupted, msg: "interrupted"}
			}
			return err
		}
	}
	if err := a.printMessage(info); err != nil {
		return err
	}
	if info.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_FAILED {
		return &exitError{code: ExitError, msg: fmt.Sprintf("sandbox %s failed (%s)", sb.ID(), protoview.EnumName(info.GetEndReason()))}
	}
	return nil
}

// isCallerInterrupt reports whether err is the cancellation of the command
// context itself, as an interrupt causes it. A cancellation that the server
// reports while the command context is still live, or a deadline, is not an
// interrupt.
func isCallerInterrupt(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) && ctx.Err() == context.Canceled
}

func (a *app) sandboxByArg(fs *flag.FlagSet, args []string) (*ownsand.Sandbox, error) {
	rest, err := a.positional(fs, args, "sandbox-id")
	if err != nil {
		return nil, err
	}
	if err := idArg("sandbox-id", rest[0]); err != nil {
		return nil, err
	}
	org, err := a.orgSetup()
	if err != nil {
		return nil, err
	}
	return a.client.Sandbox(org, rest[0])
}

func (a *app) sandboxGet(ctx context.Context, name string, args []string) error {
	s, err := a.sandboxByArg(a.newFlags(name), args)
	if err != nil {
		return err
	}
	sb, err := s.Get(ctx)
	if err != nil {
		return err
	}
	return a.printMessage(sb)
}

func (a *app) sandboxDelete(ctx context.Context, name string, args []string) error {
	s, err := a.sandboxByArg(a.newFlags(name), args)
	if err != nil {
		return err
	}
	sb, err := s.Delete(ctx)
	if err != nil {
		return err
	}
	return a.printMessage(sb)
}

func (a *app) sandboxPause(ctx context.Context, name string, args []string) error {
	s, err := a.sandboxByArg(a.newFlags(name), args)
	if err != nil {
		return err
	}
	sb, err := s.Pause(ctx)
	if err != nil {
		return err
	}
	return a.printMessage(sb)
}

func (a *app) sandboxResume(ctx context.Context, name string, args []string) error {
	s, err := a.sandboxByArg(a.newFlags(name), args)
	if err != nil {
		return err
	}
	sb, err := s.Resume(ctx)
	if err != nil {
		return err
	}
	return a.printMessage(sb)
}

func (a *app) sandboxList(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	page := addPageFlags(fs)
	device := fs.String("device", "", "only sandboxes on this device")
	state := fs.String("state", "", "only sandboxes in this state")
	ended := fs.Bool("include-ended", false, "include deleted and failed sandboxes")
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	// Validate --state before the organization and credential setup, as
	// device list does, so that a usage error never depends on sign-in.
	var st *ownsandv1.SandboxState
	if *state != "" {
		parsed, err := parseSandboxState(*state)
		if err != nil {
			return err
		}
		st = &parsed
	}
	org, err := a.orgSetup()
	if err != nil {
		return err
	}
	req := &ownsandv1.ListSandboxesRequest{OrganizationId: org, PageSize: page.size, PageToken: page.token, IncludeEnded: *ended, State: st}
	if *device != "" {
		req.DeviceId = device
	}
	res, err := a.client.Sandboxes().List(ctx, req)
	if err != nil {
		return err
	}
	return a.printList(res, res.GetNextPageToken(), []string{"ID", "STATE", "GUEST", "DEVICE", "RESOURCES", "CREATED"}, sandboxRows(res.GetSandboxes()))
}
