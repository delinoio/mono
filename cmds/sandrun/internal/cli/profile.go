// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"flag"
	"fmt"
	"strconv"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// Runner profiles.

// noMaxTTL is the --max-ttl value of a profile without a maximum lifetime, and
// its text in tables. The API accepts it for DEV_SESSION profiles only.
const noMaxTTL = "none"

type profileFlags struct {
	name, kind, integration, workspace, os, image, template stringFlag
	vcpu                                                    int32Flag
	memory, disk                                            int64Flag
	idleTTL, maxTTL, maxQueueWait, priority                 stringFlag
	warm                                                    int32Flag
}

// errWindowsBaseImage is returned when a profile would use a Windows base
// image, which OwnSand does not provide. A template does not help: the API
// rejects every Windows guest profile for now, so the diagnostic says so.
//
// Workaround: OwnSand creates Windows guests only with NONE networking, but
// SandRun requires OUTBOUND for every runner. Remove the wording about the
// limitation, here and in the --os and --template help, when the API accepts
// Windows runner profiles.
var errWindowsBaseImage = usageErr("no Windows base image is available, and Windows guest profiles cannot currently be saved, with a base image or with --template: OwnSand Windows guests require NONE networking but SandRun requires OUTBOUND; use --os linux or --os macos")

func addProfileFlags(fs *flag.FlagSet, create bool) *profileFlags {
	f := &profileFlags{}
	fs.Var(&f.name, "name", "profile name (lowercase kebab-case)")
	if create {
		fs.Var(&f.kind, "kind", "workload kind: github-job, agent-session or dev-session")
		fs.Var(&f.integration, "integration", "agent integration ID (agent-session)")
		fs.Var(&f.os, "os", "guest OS: linux or macos (windows profiles cannot currently be saved, with or without --template)")
	}
	fs.Var(&f.workspace, "workspace-path", "absolute guest workspace path (dev-session)")
	if create {
		fs.Var(&f.image, "image", "OwnSand base image: linux or macos (default: the guest OS; there is no windows base image)")
		fs.Var(&f.template, "template", "OwnSand template ID instead of a base image (a windows guest profile cannot currently be saved, even with a template)")
	} else {
		fs.Var(&f.image, "image", "OwnSand base image: linux or macos (omit --image and --template to keep the current source)")
		fs.Var(&f.template, "template", "OwnSand template ID instead of a base image (a windows guest profile cannot currently be saved, even with a template; omit --image and --template to keep the current source)")
	}
	fs.Var(&f.vcpu, "vcpu", "vCPU count")
	fs.Var(&f.memory, "memory-mib", "memory in MiB")
	fs.Var(&f.disk, "disk-gib", "disk in GiB")
	fs.Var(&f.idleTTL, "idle-ttl", "idle TTL, for example 1h")
	if create {
		fs.Var(&f.maxTTL, "max-ttl", "maximum TTL, for example 24h or 7d (required for github-job and agent-session; for dev-session, omit it or pass none for no maximum lifetime)")
	} else {
		fs.Var(&f.maxTTL, "max-ttl", "maximum TTL, for example 24h or 7d (none removes the maximum lifetime of a dev-session profile)")
	}
	fs.Var(&f.maxQueueWait, "max-queue-wait", "maximum queue wait, for example 30m")
	fs.Var(&f.priority, "priority", "priority: high, normal or low")
	fs.Var(&f.warm, "warm-count", "warm runners (0 to 10)")
	return f
}

// setsResources reports whether a resource flag is set.
func (f *profileFlags) setsResources() bool { return f.vcpu.set || f.memory.set || f.disk.set }

// apply copies the set flags into p and returns the field mask paths of
// UpdateRunnerProfile.
func (f *profileFlags) apply(p *sandrunv1.RunnerProfile) ([]string, error) {
	var paths []string
	if f.name.set {
		p.Name = f.name.v
		paths = append(paths, "name")
	}
	if f.workspace.set {
		p.WorkspacePath = f.workspace.v
		paths = append(paths, "workspace_path")
	}
	switch {
	case f.image.set && f.template.set:
		return nil, usageErr("pass only one of --image and --template")
	case f.image.set:
		os, err := parseEnum("image", f.image.v, osValues)
		if err != nil {
			return nil, err
		}
		if os == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
			return nil, errWindowsBaseImage
		}
		p.Source = &sandrunv1.RunnerProfile_BaseImage{BaseImage: os}
		paths = append(paths, "source")
	case f.template.set:
		p.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: f.template.v}
		paths = append(paths, "source")
	}
	if f.setsResources() {
		if p.Resources == nil {
			p.Resources = &sandrunv1.Resources{}
		}
		var resourcePaths []string
		if f.vcpu.set {
			p.Resources.VcpuCount = f.vcpu.v
			resourcePaths = append(resourcePaths, "resources.vcpu_count")
		}
		if f.memory.set {
			p.Resources.MemoryMib = f.memory.v
			resourcePaths = append(resourcePaths, "resources.memory_mib")
		}
		if f.disk.set {
			p.Resources.DiskGib = f.disk.v
			resourcePaths = append(resourcePaths, "resources.disk_gib")
		}
		if len(resourcePaths) == 3 {
			paths = append(paths, "resources")
		} else {
			paths = append(paths, resourcePaths...)
		}
	}
	for _, d := range []struct {
		f     *stringFlag
		name  string
		path  string
		field **durationpb.Duration
	}{
		{&f.idleTTL, "idle-ttl", "idle_ttl", &p.IdleTtl},
		{&f.maxTTL, "max-ttl", "max_ttl", &p.MaxTtl},
		{&f.maxQueueWait, "max-queue-wait", "max_queue_wait", &p.MaxQueueWait},
	} {
		if !d.f.set {
			continue
		}
		if d.f == &f.maxTTL && d.f.v == noMaxTTL {
			// The masked path without a value clears the maximum lifetime.
			*d.field = nil
			paths = append(paths, d.path)
			continue
		}
		v, err := parseDuration(d.name, d.f.v)
		if err != nil {
			return nil, err
		}
		*d.field = durationpb.New(v)
		paths = append(paths, d.path)
	}
	if f.priority.set {
		pr, err := parseEnum("priority", f.priority.v, priorityValues)
		if err != nil {
			return nil, err
		}
		p.Priority = pr
		paths = append(paths, "priority")
	}
	if f.warm.set {
		p.WarmCount = f.warm.v
		paths = append(paths, "warm_count")
	}
	return paths, nil
}

func (a *app) profileCreate(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	f := addProfileFlags(fs, true)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	kind, err := parseEnum("kind", f.kind.v, kindValues)
	if err != nil {
		return err
	}
	osys, err := parseEnum("os", f.os.v, osValues)
	if err != nil {
		return err
	}
	p := &sandrunv1.RunnerProfile{WorkloadKind: kind, GuestOs: osys, AgentIntegrationId: f.integration.v, NetworkMode: sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND, Source: &sandrunv1.RunnerProfile_BaseImage{BaseImage: osys}}
	if _, err := f.apply(p); err != nil {
		return err
	}
	// A Windows guest has no OwnSand base image, whichever image the flags
	// name, so it needs a template source.
	if _, isBaseImage := p.GetSource().(*sandrunv1.RunnerProfile_BaseImage); isBaseImage && (osys == sandrunv1.GuestOs_GUEST_OS_WINDOWS || p.GetBaseImage() == sandrunv1.GuestOs_GUEST_OS_WINDOWS) {
		return errWindowsBaseImage
	}
	if p.GetName() == "" {
		return usageErr("--name is required")
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.RunnerProfiles().CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: org, Profile: p}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetProfile())
}

func (a *app) profileList(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	kind := fs.String("kind", "", "only this workload kind: github-job, agent-session or dev-session")
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	req := &sandrunv1.ListRunnerProfilesRequest{PageSize: 200}
	if *kind != "" {
		k, err := parseEnum("kind", *kind, kindValues)
		if err != nil {
			return err
		}
		req.WorkloadKind = k
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	req.OrganizationId = org
	items, err := sandrun.Collect(c.AllRunnerProfiles(ctx, req))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, p := range items {
		r := p.GetResources()
		rows = append(rows, []string{p.GetRunnerProfileId(), p.GetName(), enumName(p.GetWorkloadKind()), enumName(p.GetGuestOs()),
			fmt.Sprintf("%d vCPU, %d MiB, %d GiB", r.GetVcpuCount(), r.GetMemoryMib(), r.GetDiskGib()), enumName(p.GetPriority()), strconv.Itoa(int(p.GetWarmCount()))})
	}
	return a.printList(&sandrunv1.ListRunnerProfilesResponse{Profiles: items}, []string{"id", "name", "kind", "os", "resources", "priority", "warm"}, rows)
}

func (a *app) profileGet(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.RunnerProfiles().GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: org, RunnerProfileId: rest[0]}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetProfile())
}

func (a *app) profileUpdate(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	f := addProfileFlags(fs, false)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	p := &sandrunv1.RunnerProfile{}
	paths, err := f.apply(p)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return usageErr("nothing to update: pass at least one profile flag")
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.RunnerProfiles().UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
		OrganizationId: org, RunnerProfileId: rest[0], Profile: p, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths},
	}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetProfile())
}

func (a *app) profileDelete(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	if _, err := c.RunnerProfiles().DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{OrganizationId: org, RunnerProfileId: rest[0]})); err != nil {
		return err
	}
	fmt.Fprintf(a.env.Stderr, "Deleted the runner profile %s.\n", rest[0])
	return nil
}
