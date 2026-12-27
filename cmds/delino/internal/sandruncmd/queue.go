// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/delino/internal/protoview"
	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// Requests and runners.

func requestRow(r *sandrunv1.Request) []string {
	return []string{r.GetRequestId(), protoview.EnumName(r.GetKind()), protoview.EnumName(r.GetState()), protoview.EnumName(r.GetPriority()), r.GetRunnerProfileId(), protoview.Time(r.GetQueuedAt())}
}

var requestHeaders = []string{"id", "kind", "state", "priority", "profile", "queued"}

// mergeRequests merges the pages of ListRequests by request_id, as the API
// contract requires: a request that ends between two page reads can be
// listed a second time. The later copy is the current one and its position
// follows the server order, so it replaces the earlier copy.
func mergeRequests(items []*sandrunv1.Request) []*sandrunv1.Request {
	last := make(map[string]int, len(items))
	for i, r := range items {
		last[r.GetRequestId()] = i
	}
	merged := make([]*sandrunv1.Request, 0, len(last))
	for i, r := range items {
		if last[r.GetRequestId()] == i {
			merged = append(merged, r)
		}
	}
	return merged
}

func (a *app) requestList(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	kind := fs.String("kind", "", "only this workload kind")
	var states multiFlag
	fs.Var(&states, "state", "only this state (repeatable)")
	profile := fs.String("profile", "", "only this runner profile ID")
	ended := fs.Bool("include-ended", false, "include ended requests")
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	req := &sandrunv1.ListRequestsRequest{PageSize: 200, RunnerProfileId: *profile, IncludeEnded: *ended}
	if *kind != "" {
		k, err := parseEnum("kind", *kind, kindValues)
		if err != nil {
			return err
		}
		req.Kind = k
	}
	for _, s := range states {
		st, err := parseEnum("state", s, requestStateValues)
		if err != nil {
			return err
		}
		req.States = append(req.States, st)
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	req.OrganizationId = org
	items, err := sandrun.Collect(c.AllRequests(ctx, req))
	if err != nil {
		return err
	}
	items = mergeRequests(items)
	rows := make([][]string, 0, len(items))
	for _, r := range items {
		rows = append(rows, requestRow(r))
	}
	return a.printList(&sandrunv1.ListRequestsResponse{Requests: items}, requestHeaders, rows)
}

func (a *app) requestGet(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.Work().GetRequest(ctx, connect.NewRequest(&sandrunv1.GetRequestRequest{OrganizationId: org, RequestId: rest[0]}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetRequest())
}

func (a *app) requestCancel(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.Work().CancelRequest(ctx, connect.NewRequest(&sandrunv1.CancelRequestRequest{OrganizationId: org, RequestId: rest[0]}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetRequest())
}

func runnerRow(r *sandrunv1.Runner) []string {
	return []string{r.GetRunnerId(), protoview.EnumName(r.GetKind()), protoview.EnumName(r.GetState()), protoview.EnumName(r.GetGuestOs()), r.GetRequestId(), r.GetOwnsandDeviceId()}
}

var runnerHeaders = []string{"id", "kind", "state", "os", "request", "device"}

func (a *app) runnerList(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	profile := fs.String("profile", "", "only this runner profile ID")
	ended := fs.Bool("include-ended", false, "include ended runners")
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	items, err := sandrun.Collect(c.AllRunners(ctx, &sandrunv1.ListRunnersRequest{OrganizationId: org, PageSize: 200, RunnerProfileId: *profile, IncludeEnded: *ended}))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, r := range items {
		rows = append(rows, runnerRow(r))
	}
	return a.printList(&sandrunv1.ListRunnersResponse{Runners: items}, runnerHeaders, rows)
}

func (a *app) runnerGet(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.Work().GetRunner(ctx, connect.NewRequest(&sandrunv1.GetRunnerRequest{OrganizationId: org, RunnerId: rest[0]}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetRunner())
}

func (a *app) runnerDelete(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.Work().DeleteRunner(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerRequest{OrganizationId: org, RunnerId: rest[0]}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetRunner())
}
