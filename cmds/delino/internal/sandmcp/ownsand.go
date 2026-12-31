// SPDX-License-Identifier: Apache-2.0

package sandmcp

import (
	"context"
	"errors"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/cmds/delino/internal/sandapi"
	"github.com/delinoio/mono/go/ownsand"
	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

type sandboxID struct {
	ID string `json:"sandbox_id"`
}

type poolID struct {
	ID string `json:"warm_pool_id"`
}

type snapshotID struct {
	ID string `json:"snapshot_id"`
}

type source struct {
	Image    string `json:"base_image,omitempty" jsonschema:"linux, macos or windows"`
	Template string `json:"template_id,omitempty"`
	Snapshot string `json:"snapshot_id,omitempty"`
}

type resources struct {
	VCPU   int32 `json:"vcpu_count"`
	Memory int64 `json:"memory_mib"`
	Disk   int64 `json:"disk_gib"`
}

type placement struct {
	Device string `json:"device_id,omitempty"`
	OS     string `json:"host_os,omitempty" jsonschema:"linux, macos or windows"`
	Arch   string `json:"arch,omitempty" jsonschema:"amd64 or arm64"`
}

type Capacity struct {
	Source    source            `json:"source" jsonschema:"exactly one base image, snapshot or template"`
	Resources resources         `json:"resources"`
	Idle      string            `json:"idle_ttl" jsonschema:"positive duration, e.g. 30m"`
	Max       string            `json:"max_ttl,omitempty" jsonschema:"positive duration, e.g. 2h"`
	Network   string            `json:"network,omitempty" jsonschema:"outbound or none"`
	Placement placement         `json:"placement,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
}

type createSandbox struct {
	Capacity
	Priority string `json:"priority,omitempty" jsonschema:"low, normal or high"`
	Queue    string `json:"max_queue_wait,omitempty" jsonschema:"duration up to 24h, omit for immediate placement"`
	Wait     int    `json:"wait_seconds,omitempty" jsonschema:"0 to 50, default 0"`
}

type createPool struct {
	Capacity
	Name  string `json:"name"`
	Count int32  `json:"target_count"`
}

type updatePool struct {
	ID       string             `json:"warm_pool_id"`
	Count    *int32             `json:"target_count,omitempty"`
	Idle     string             `json:"idle_ttl,omitempty"`
	Max      string             `json:"max_ttl,omitempty"`
	ClearMax bool               `json:"clear_max_ttl,omitempty"`
	Labels   *map[string]string `json:"labels,omitempty"`
}

type sandboxPage struct {
	Page
	Device       *string `json:"device_id,omitempty"`
	IncludeEnded bool    `json:"include_ended,omitempty"`
}

type snapshotPage struct {
	Page
	Device  *string `json:"device_id,omitempty"`
	Sandbox *string `json:"sandbox_id,omitempty"`
}

func duration(v string) (time.Duration, error) {
	if v == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, invalidInput("expected a positive duration such as 15m")
	}
	return d, nil
}

func (in Capacity) params() (ownsand.CreateSandboxParams, error) {
	p := ownsand.CreateSandboxParams{
		BaseImage:  sandapi.Enum[pb.BaseImage](pb.BaseImage_value, "BASE_IMAGE_", in.Source.Image),
		SnapshotID: in.Source.Snapshot, TemplateID: in.Source.Template,
		Resources: ownsand.Resources{VCPUCount: in.Resources.VCPU, MemoryMiB: in.Resources.Memory, DiskGiB: in.Resources.Disk},
		DeviceID:  in.Placement.Device, Network: sandapi.Enum[pb.NetworkMode](pb.NetworkMode_value, "NETWORK_MODE_", in.Network), Labels: in.Labels,
	}
	if in.Source.Image != "" && p.BaseImage == 0 || in.Network != "" && p.Network == 0 {
		return p, invalidInput("invalid base image or network")
	}
	if in.Placement.OS != "" {
		os := sandapi.Enum[pb.HostOs](pb.HostOs_value, "HOST_OS_", in.Placement.OS)
		if os == 0 {
			return p, invalidInput("invalid host_os")
		}
		p.HostOS = &os
	}
	if in.Placement.Arch != "" {
		arch := sandapi.Enum[pb.Arch](pb.Arch_value, "ARCH_", in.Placement.Arch)
		if arch == 0 {
			return p, invalidInput("invalid arch")
		}
		p.Arch = &arch
	}
	var err error
	p.IdleTTL, err = duration(in.Idle)
	if err != nil {
		return p, err
	}
	p.MaxTTL, err = duration(in.Max)
	return p, err
}

type ownClient func(context.Context) (*ownsand.Client, error)

func ownRPC[I any, O proto.Message](s *mcp.Server, client ownClient, name, description string, call func(context.Context, *ownsand.Client, I) (O, error)) {
	rpc(s, "ownsand_"+name, description, func(ctx context.Context, in I) (O, error) {
		c, err := client(ctx)
		if err != nil {
			var zero O
			return zero, err
		}
		return call(ctx, c, in)
	})
}

func registerOwnSand(s *mcp.Server, c sandapi.Config) {
	client := func(ctx context.Context) (*ownsand.Client, error) {
		key, token, err := c.Credential(ctx)
		if err != nil {
			return nil, err
		}
		return ownsand.New(ownsand.Options{BaseURL: c.Origin, OrganizationID: c.Org, Logger: c.Logger, APIKey: key, TokenSource: token, HTTPClient: c.HTTPClient, LookupEnv: c.LookupEnv, Transport: ownsand.TransportRelay})
	}
	ownRPC(s, client, "list_devices", "List host_load CPU and available memory, new_work_paused, limits, allocation and capabilities.guest_oses.", func(ctx context.Context, c *ownsand.Client, in Page) (*pb.ListDevicesResponse, error) {
		return c.Devices().List(ctx, &pb.ListDevicesRequest{PageSize: in.Size, PageToken: in.Token})
	})
	ownRPC(s, client, "list_templates", "List reusable sandbox templates.", func(ctx context.Context, c *ownsand.Client, in Page) (*pb.ListTemplatesResponse, error) {
		return c.Snapshots().ListTemplates(ctx, &pb.ListTemplatesRequest{PageSize: in.Size, PageToken: in.Token})
	})
	ownRPC(s, client, "list_pools", "List warm pools and ready capacity.", func(ctx context.Context, c *ownsand.Client, in Page) (*pb.ListWarmPoolsResponse, error) {
		return c.WarmPools().List(ctx, &pb.ListWarmPoolsRequest{PageSize: in.Size, PageToken: in.Token})
	})
	ownRPC(s, client, "create_pool", "Create a warm pool with target_count 0 to 50.", func(ctx context.Context, c *ownsand.Client, in createPool) (*pb.CreateWarmPoolResponse, error) {
		if in.Name == "" || in.Count < 0 || in.Count > 50 {
			return nil, invalidInput("provide a pool name and target_count from 0 to 50")
		}
		p, err := in.params()
		if err != nil {
			return nil, err
		}
		req, err := p.WarmPoolRequest(in.Name, in.Count)
		if err != nil {
			return nil, invalid(err)
		}
		return c.WarmPools().Create(ctx, req)
	})
	ownRPC(s, client, "update_pool", "Change capacity, lifetimes or labels. Empty labels clear the labels.", updateWarmPool)
	ownRPC(s, client, "delete_pool", "Delete a warm pool.", func(ctx context.Context, c *ownsand.Client, in poolID) (*pb.DeleteWarmPoolResponse, error) {
		return c.WarmPools().Delete(ctx, &pb.DeleteWarmPoolRequest{WarmPoolId: in.ID})
	})
	ownRPC(s, client, "create_sandbox", "Provision a sandbox. Check sandbox.state before exec or attachment.", provision)
	ownRPC(s, client, "list_sandboxes", "List sandboxes including queued placements.", func(ctx context.Context, c *ownsand.Client, in sandboxPage) (*pb.ListSandboxesResponse, error) {
		return c.Sandboxes().List(ctx, &pb.ListSandboxesRequest{PageSize: in.Size, PageToken: in.Token, DeviceId: in.Device, IncludeEnded: in.IncludeEnded})
	})
	ownRPC(s, client, "get_sandbox", "Get current sandbox state.", func(ctx context.Context, c *ownsand.Client, in sandboxID) (*pb.GetSandboxResponse, error) {
		return c.Sandboxes().Get(ctx, &pb.GetSandboxRequest{SandboxId: in.ID})
	})
	ownRPC(s, client, "pause_sandbox", "Pause a running sandbox.", func(ctx context.Context, c *ownsand.Client, in sandboxID) (*pb.PauseSandboxResponse, error) {
		return c.Sandboxes().Pause(ctx, &pb.PauseSandboxRequest{SandboxId: in.ID})
	})
	ownRPC(s, client, "resume_sandbox", "Resume a paused sandbox.", func(ctx context.Context, c *ownsand.Client, in sandboxID) (*pb.ResumeSandboxResponse, error) {
		return c.Sandboxes().Resume(ctx, &pb.ResumeSandboxRequest{SandboxId: in.ID})
	})
	ownRPC(s, client, "delete_sandbox", "Delete a sandbox and its contents.", func(ctx context.Context, c *ownsand.Client, in sandboxID) (*pb.DeleteSandboxResponse, error) {
		return c.Sandboxes().Delete(ctx, &pb.DeleteSandboxRequest{SandboxId: in.ID})
	})
	ownRPC(s, client, "create_snapshot", "Create a sandbox snapshot.", func(ctx context.Context, c *ownsand.Client, in sandboxID) (*pb.CreateSnapshotResponse, error) {
		return c.Snapshots().Create(ctx, &pb.CreateSnapshotRequest{SandboxId: in.ID})
	})
	ownRPC(s, client, "list_snapshots", "List available snapshots.", func(ctx context.Context, c *ownsand.Client, in snapshotPage) (*pb.ListSnapshotsResponse, error) {
		return c.Snapshots().List(ctx, &pb.ListSnapshotsRequest{PageSize: in.Size, PageToken: in.Token, DeviceId: in.Device, SandboxId: in.Sandbox})
	})
	ownRPC(s, client, "delete_snapshot", "Delete a snapshot.", func(ctx context.Context, c *ownsand.Client, in snapshotID) (*pb.DeleteSnapshotResponse, error) {
		return c.Snapshots().Delete(ctx, &pb.DeleteSnapshotRequest{SnapshotId: in.ID})
	})
	registerGuest(s, client)
}

func updateWarmPool(ctx context.Context, c *ownsand.Client, in updatePool) (*pb.UpdateWarmPoolResponse, error) {
	if in.Count != nil && (*in.Count < 0 || *in.Count > 50) || in.Max != "" && in.ClearMax {
		return nil, invalidInput("invalid target_count or conflicting max_ttl options")
	}
	m := &pb.UpdateWarmPoolRequest{WarmPoolId: in.ID, TargetCount: in.Count, ClearMaxTtl: in.ClearMax}
	if in.Labels != nil {
		m.Labels = &pb.WarmPoolLabels{Labels: *in.Labels}
	}
	idle, err := duration(in.Idle)
	if err != nil {
		return nil, err
	}
	maxTTL, err := duration(in.Max)
	if err != nil {
		return nil, err
	}
	if idle != 0 {
		m.IdleTtl = durationpb.New(idle)
	}
	if maxTTL != 0 {
		m.MaxTtl = durationpb.New(maxTTL)
	}
	return c.WarmPools().Update(ctx, m)
}

func provision(ctx context.Context, c *ownsand.Client, in createSandbox) (*pb.CreateSandboxResponse, error) {
	if in.Wait < 0 || in.Wait > 50 {
		return nil, invalidInput("wait_seconds must be between 0 and 50")
	}
	p, err := in.params()
	if err != nil {
		return nil, err
	}
	p.Priority = sandapi.Enum[pb.SandboxPriority](pb.SandboxPriority_value, "SANDBOX_PRIORITY_", in.Priority)
	if in.Priority != "" && p.Priority == 0 {
		return nil, invalidInput("invalid priority")
	}
	p.MaxQueueWait, err = duration(in.Queue)
	if err != nil {
		return nil, err
	}
	sb, err := c.CreateSandbox(ctx, p)
	if err != nil {
		return nil, err
	}
	defer sb.Close()
	if in.Wait > 0 && !ownsand.IsStable(sb.Info().GetState()) {
		wait, cancel := context.WithTimeout(ctx, time.Duration(in.Wait)*time.Second)
		defer cancel()
		_, err = sb.WaitStable(wait)
		if err != nil && !errors.Is(wait.Err(), context.DeadlineExceeded) {
			return nil, err
		}
	}
	return &pb.CreateSandboxResponse{Sandbox: sb.Info()}, nil
}
