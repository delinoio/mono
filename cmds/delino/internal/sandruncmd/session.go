// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/cmds/delino/internal/protoview"
	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func sessionRow(s *sandrunv1.DevSession) []string {
	return []string{s.GetDevSessionId(), s.GetRunnerProfileName(), protoview.EnumName(s.GetGuestOs()), protoview.EnumName(s.GetState()), s.GetLabel(), protoview.Time(s.GetQueuedAt())}
}

var sessionHeaders = []string{"id", "profile", "os", "state", "label", "queued"}

func (a *app) sessionProfiles(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	items, err := sandrun.Collect(c.AllDevSessionProfiles(ctx, &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: org, PageSize: 200}))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, p := range items {
		r := p.GetResources()
		rows = append(rows, []string{p.GetName(), protoview.EnumName(p.GetGuestOs()), fmt.Sprintf("%d vCPU, %d MiB, %d GiB", r.GetVcpuCount(), r.GetMemoryMib(), r.GetDiskGib()),
			p.GetWorkspacePath(), dur(p.GetIdleTtl()), maxTTLText(p.GetMaxTtl()), dur(p.GetMaxQueueWait())})
	}
	return a.printList(&sandrunv1.ListDevSessionProfilesResponse{Profiles: items}, []string{"name", "os", "resources", "workspace", "idle ttl", "max ttl", "max queue wait"}, rows)
}

// maxTTLText is the maximum TTL of a dev session profile in a table. An absent
// value means that the dev sessions have no maximum lifetime.
func maxTTLText(d *durationpb.Duration) string {
	if d == nil {
		return noMaxTTL
	}
	return dur(d)
}

// resolveProfile returns the DEV_SESSION profile with the name.
func resolveProfile(ctx context.Context, c *sandrun.Client, org, name string) (*sandrunv1.DevSessionProfile, error) {
	for p, err := range c.AllDevSessionProfiles(ctx, &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: org, PageSize: 200}) {
		if err != nil {
			return nil, err
		}
		if p.GetName() == name {
			return p, nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("no dev session profile is named %q; 'delino sandrun session profiles' lists them", name))
}

func (a *app) sessionCreate(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	requestID := fs.String("client-request-id", "", "UUID v7 to reuse when retrying this creation")
	label := fs.String("label", "", "label for display (at most 100 characters)")
	var wait stringFlag
	fs.Var(&wait, "wait", "wait up to this positive duration for the session to run or end, for example 10m")
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	d, err := parseSessionWaitBound("wait", wait)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	prof, err := resolveProfile(ctx, c, org, rest[0])
	if err != nil {
		return err
	}
	res, err := c.DevSessions().CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: org, RunnerProfileId: prof.GetRunnerProfileId(), Label: *label, ClientRequestId: *requestID}))
	if err != nil {
		return err
	}
	s := res.Msg.GetDevSession()
	if d == 0 {
		return a.printMessage(s)
	}
	waitCtx := ctx
	var cancel context.CancelFunc
	if d > 0 {
		waitCtx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	return a.waitAndPrint(ctx, waitCtx, c, org, s.GetDevSessionId(), d, s)
}

func parseSessionWaitBound(name string, bound stringFlag) (time.Duration, error) {
	if !bound.set {
		return 0, nil
	}
	d, err := parseDuration(name, bound.v)
	if err != nil {
		return 0, err
	}
	if d == 0 {
		return 0, usageErr("--%s: duration must be positive", name)
	}
	return d, nil
}

// waitAndPrint reports the outcome of a dev session wait. callerCtx is the
// invocation context and waitCtx carries the wait deadline. For create, it
// prints the latest session even on failure and falls back to the created
// session if polling did not read one.
func (a *app) waitAndPrint(callerCtx, waitCtx context.Context, c *sandrun.Client, org, id string, d time.Duration, created *sandrunv1.DevSession) error {
	s, err := c.WaitDevSession(waitCtx, sandrun.WaitDevSessionParams{OrganizationID: org, DevSessionID: id})
	if s == nil {
		s = created
	}
	if errors.Is(err, context.DeadlineExceeded) && callerCtx.Err() == nil && s != nil {
		err = nil
	}
	if err != nil && created == nil {
		return err
	}
	printErr := a.printMessage(s)
	if err != nil {
		return err
	}
	if printErr != nil {
		return printErr
	}
	switch {
	case s.GetState() == sandrunv1.RequestState_REQUEST_STATE_RUNNING:
		return nil
	case sandrun.IsTerminalState(s.GetState()):
		return &exitError{code: ExitError, msg: fmt.Sprintf("the dev session ended: %s (%s)", protoview.EnumName(s.GetState()), protoview.EnumName(s.GetEndReason()))}
	}
	return &exitError{code: ExitError, msg: fmt.Sprintf("the dev session is still %s after %s", protoview.EnumName(s.GetState()), d)}
}

func (a *app) sessionWait(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	var timeout stringFlag
	fs.Var(&timeout, "timeout", "stop waiting after this positive duration (default: no limit)")
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	d, err := parseSessionWaitBound("timeout", timeout)
	if err != nil {
		return err
	}
	callerCtx := ctx
	if d > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
		// Client setup reads the stored sign-in synchronously. Bound that
		// first read by the wait timeout too, including a Windows store lock.
		previous := a.ctx
		a.ctx = ctx
		defer func() { a.ctx = previous }()
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	return a.waitAndPrint(callerCtx, ctx, c, org, rest[0], d, nil)
}

func (a *app) sessionList(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	all := fs.Bool("all", false, "list the dev sessions of every member, not only the caller's")
	ended := fs.Bool("include-ended", false, "include ended dev sessions")
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	req := &sandrunv1.ListDevSessionsRequest{OrganizationId: org, PageSize: 200, IncludeEnded: *ended}
	if !*all {
		req.Owner = &sandrunv1.ListDevSessionsRequest_OwnedByCaller{OwnedByCaller: true}
	}
	items, err := sandrun.Collect(c.AllDevSessions(ctx, req))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, s := range items {
		rows = append(rows, sessionRow(s))
	}
	return a.printList(&sandrunv1.ListDevSessionsResponse{DevSessions: items}, sessionHeaders, rows)
}

func (a *app) sessionGet(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.DevSessions().GetDevSession(ctx, connect.NewRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: org, DevSessionId: rest[0]}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetDevSession())
}

// sessionPause starts the pause and prints the session, which is PAUSING until
// its sandbox is paused.
func (a *app) sessionPause(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.DevSessions().PauseDevSession(ctx, connect.NewRequest(&sandrunv1.PauseDevSessionRequest{OrganizationId: org, DevSessionId: rest[0]}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetDevSession())
}

// sessionResume queues the resume and prints the session; 'delino sandrun session
// wait' waits until it is RUNNING.
func (a *app) sessionResume(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.DevSessions().ResumeDevSession(ctx, connect.NewRequest(&sandrunv1.ResumeDevSessionRequest{OrganizationId: org, DevSessionId: rest[0]}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetDevSession())
}

func (a *app) sessionDelete(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.DevSessions().DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: org, DevSessionId: rest[0]}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetDevSession())
}
