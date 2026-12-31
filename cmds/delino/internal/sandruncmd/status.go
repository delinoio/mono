// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/delino/internal/protoview"
	"github.com/delinoio/mono/cmds/delino/internal/term"
	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// status prints the queue, the runners by state and the device pool.
func (a *app) status(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	// A paused dev session whose resume waits for capacity is in the same queue.
	queued, err := sandrun.Collect(c.AllRequests(ctx, &sandrunv1.ListRequestsRequest{OrganizationId: org, PageSize: 200, States: []sandrunv1.RequestState{
		sandrunv1.RequestState_REQUEST_STATE_QUEUED, sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED}}))
	if err != nil {
		return err
	}
	runners, err := sandrun.Collect(c.AllRunners(ctx, &sandrunv1.ListRunnersRequest{OrganizationId: org, PageSize: 200}))
	if err != nil {
		return err
	}
	linkRes, err := c.OwnSandLinks().GetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{OrganizationId: org}))
	if err != nil {
		return err
	}
	link := linkRes.Msg.GetLink()
	linkRequired := link.GetState() != sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE
	var devices []*sandrunv1.DeviceCapacity
	if !linkRequired {
		capRes, err := c.Work().GetCapacity(ctx, connect.NewRequest(&sandrunv1.GetCapacityRequest{OrganizationId: org}))
		if err != nil {
			return err
		}
		devices = capRes.Msg.GetDevices()
	}
	byState := map[string]int{}
	for _, r := range runners {
		byState[protoview.EnumName(r.GetState())]++
	}
	if a.fmt == FormatJSON {
		q, err := protoList(queued)
		if err != nil {
			return err
		}
		d, err := protoList(devices)
		if err != nil {
			return err
		}
		summary := map[string]any{"queue": q, "runners_by_state": byState, "devices": d}
		if linkRequired {
			summary["ownsand_link_required"] = true
		}
		return writeJSON(a.env.Stdout, summary)
	}
	w := &term.StickyWriter{W: a.env.Stdout}
	fmt.Fprintf(w, "%s (%d queued)\n", a.bold("Queue"), len(queued))
	rows := make([][]string, 0, len(queued))
	for _, r := range queued {
		rows = append(rows, requestRow(r))
	}
	if len(rows) > 0 {
		if err := a.printTable(w, requestHeaders, rows); err != nil {
			return err
		}
	}
	fmt.Fprintf(w, "\n%s (%d)\n", a.bold("Runners"), len(runners))
	states := make([]string, 0, len(byState))
	for s := range byState {
		states = append(states, s)
	}
	sortStrings(states)
	for _, s := range states {
		fmt.Fprintf(w, "  %s: %d\n", s, byState[s])
	}
	if linkRequired {
		fmt.Fprintf(w, "\n%s\n", a.bold("Devices"))
		switch {
		case link == nil:
			fmt.Fprintln(w, "  Check OwnSand setup in the same organization in Delino Console.")
		case link.GetState() == sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_INVALID:
			fmt.Fprintln(w, "  Ask an admin to check OwnSand access in Delino Console.")
		default:
			fmt.Fprintln(w, "  Ask an admin to check OwnSand setup in Delino Console.")
		}
		return w.Err
	}
	fmt.Fprintf(w, "\n%s (%d)\n", a.bold("Devices"), len(devices))
	drows := make([][]string, 0, len(devices))
	for _, d := range devices {
		al := d.GetAllocation()
		var cpu, memory, paused string
		if load := d.GetHostLoad(); load != nil {
			if load.CpuBusyPerMille != nil {
				cpu = fmt.Sprintf("%.1f%%", float64(load.GetCpuBusyPerMille())/10)
			}
			if load.AvailableMemoryMib != nil {
				memory = fmt.Sprintf("%d MiB", load.GetAvailableMemoryMib())
			}
		}
		if d.GetHostLoad() != nil || d.GetNewWorkPaused() || d.GetState() == sandrunv1.DeviceState_DEVICE_STATE_ONLINE {
			paused = strconv.FormatBool(d.GetNewWorkPaused())
		}
		drows = append(drows, []string{d.GetName(), protoview.EnumName(d.GetState()), d.GetHostOs() + "/" + d.GetArch(),
			fmt.Sprintf("%d/%d", al.GetVcpuCount(), d.GetEffectiveVcpuLimit()),
			fmt.Sprintf("%d/%d", al.GetMemoryMib(), d.GetLimits().GetMemoryMib()),
			fmt.Sprintf("%d/%d", al.GetDiskGib(), d.GetLimits().GetDiskGib()), cpu, memory, paused})
	}
	if len(drows) > 0 {
		if err := a.printTable(w, []string{"device", "state", "platform", "vcpu", "memory MiB", "disk GiB", "cpu busy", "available memory", "new work paused"}, drows); err != nil {
			return err
		}
	}
	return w.Err
}

// protoList converts messages to generic JSON values.
func protoList[M proto.Message](items []M) ([]any, error) {
	out := make([]any, 0, len(items))
	for _, it := range items {
		b, err := protoview.JSON.Marshal(it)
		if err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(bytes.Clone(b)))
	}
	return out, nil
}
