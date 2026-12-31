// SPDX-License-Identifier: Apache-2.0

// Package sandflowcmd implements delino sandflow.
package sandflowcmd

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/delino/internal/sandapi"
	"github.com/delinoio/mono/cmds/delino/internal/sandcmd"
	"github.com/delinoio/mono/cmds/delino/internal/signin"
	pb "github.com/delinoio/mono/protos/delino/sandflow/v1"
	api "github.com/delinoio/mono/protos/delino/sandflow/v1/sandflowv1connect"
)

func Run(ctx context.Context, env sandcmd.Env) int {
	return sandcmd.Run(ctx, env, signin.SandFlow, register)
}

func client(a *sandcmd.App) api.WorkflowServiceClient {
	return api.NewWorkflowServiceClient(a.Config, a.Origin)
}

const workflowArg = "<workflow-id>"
const runArg = "<run-id>"

func register(a *sandcmd.App) {
	workflows(a)
	submit(a)
	start := a.Command("run start", workflowArg)
	input := start.String("input-json", "", "JSON input")
	event := start.String("event-name", "", "trigger name")
	requestID := start.String("request-id", "", "UUID v7 for retries")
	start.Run = func(ctx context.Context, id string) (proto.Message, error) {
		if *input != "" && !sandapi.ValidJSON(*input) {
			return nil, sandcmd.Usage("invalid --input-json")
		}
		request, err := sandapi.RequestID(*requestID)
		if err != nil {
			return nil, sandcmd.Usage(err.Error())
		}
		return sandapi.Unary(ctx, client(a).StartRun, &pb.StartRunRequest{WorkflowId: id, InputJson: *input, EventName: *event, RequestId: request})
	}
	list := a.Command("run list", workflowArg)
	list.Columns = []string{"run_id", "status", "created_at", "updated_at"}
	page := list.String("page-token", "", "continue listing runs")
	list.Run = func(ctx context.Context, id string) (proto.Message, error) {
		return sandapi.Unary(ctx, client(a).ListRuns, &pb.ListRunsRequest{WorkflowId: id, PageToken: *page})
	}
	a.Command("run get", runArg).Run = func(ctx context.Context, id string) (proto.Message, error) {
		return sandapi.Unary(ctx, client(a).GetRun, &pb.GetRunRequest{RunId: id})
	}
	a.Command("run watch", runArg).Run = func(ctx context.Context, id string) (proto.Message, error) { return nil, watch(ctx, a, id) }
	send := a.Command("run event", runArg)
	var e sandapi.Event
	send.StringVar(&e.Name, "name", "", "event name")
	send.StringVar(&e.Step, "step-id", "", "restrict delivery to one step")
	send.StringVar(&e.Value, "value-json", "", "JSON event payload")
	send.Run = func(ctx context.Context, id string) (proto.Message, error) {
		e.RunID = id
		m, err := e.Request()
		if err != nil {
			return nil, sandcmd.Usage(err.Error())
		}
		return sandapi.Unary(ctx, client(a).SendEvent, m)
	}
	intervene := a.Command("run intervene", runArg)
	var i sandapi.Intervention
	intervene.StringVar(&i.Action, "action", "", "retry, approve, reject, event, resolve or cancel")
	intervene.StringVar(&i.Step, "step-id", "", "step ID")
	intervene.StringVar(&i.Value, "value-json", "", "JSON payload")
	intervene.Run = func(ctx context.Context, id string) (proto.Message, error) {
		i.RunID = id
		m, err := i.Request()
		if err != nil {
			return nil, sandcmd.Usage(err.Error())
		}
		return sandapi.Unary(ctx, client(a).Intervene, m)
	}
	a.Command("run cancel", runArg).Run = func(ctx context.Context, id string) (proto.Message, error) {
		return sandapi.Unary(ctx, client(a).Intervene, &pb.InterveneRequest{RunId: id, Action: pb.Action_ACTION_CANCEL})
	}
}

func workflows(a *sandcmd.App) {
	list := a.Command("workflow list", "")
	list.Columns = []string{"workflow_id", "name", "mode", "revision"}
	page := list.String("page-token", "", "continue listing workflows")
	list.Run = func(ctx context.Context, _ string) (proto.Message, error) {
		return sandapi.Unary(ctx, client(a).ListWorkflows, &pb.ListWorkflowsRequest{PageToken: *page})
	}
	save := a.Command("workflow save", "")
	w := &pb.Workflow{}
	save.StringVar(&w.WorkflowId, "workflow-id", "", "existing workflow ID")
	revision := save.Uint64("revision", 0, "current revision (zero for a new workflow)")
	save.StringVar(&w.Name, "name", "", "workflow name")
	mode := save.String("mode", "typescript", "typescript or goal")
	vendor := save.String("vendor", "", "claude-code or openai-codex")
	save.StringVar(&w.RunnerProfileId, "profile", "", "legacy runner profile ID")
	save.StringVar(&w.EventName, "event-name", "", "event trigger")
	save.StringVar(&w.Constraints, "constraints", "", "goal constraints")
	save.BoolVar(&w.AllowDelegation, "allow-delegation", false, "allow delegation")
	interval := save.Uint64("interval-seconds", 0, "scheduled interval")
	file := save.OptionalString("file", "workflow source (default stdin)")
	save.Run = func(ctx context.Context, _ string) (proto.Message, error) {
		w.Mode = sandapi.Enum[pb.Mode](pb.Mode_value, "MODE_", *mode)
		w.Vendor = sandapi.FlowVendor(*vendor)
		if strings.TrimSpace(w.Name) == "" || w.Mode == 0 || (*vendor != "" || w.Mode == pb.Mode_MODE_GOAL) && w.Vendor == 0 || *revision > math.MaxUint32 || *interval > math.MaxUint32 || (*revision == 0) != (w.WorkflowId == "") {
			return nil, sandcmd.Usage("invalid workflow name, mode, vendor, interval or revision")
		}
		w.Revision = uint32(*revision)
		w.IntervalSeconds = uint32(*interval)
		w.OrganizationId = a.Org
		source, err := a.Read(ctx, *file)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(source) == "" {
			return nil, sandcmd.Usage("workflow source is required")
		}
		w.Source = source
		return sandapi.Unary(ctx, client(a).SaveWorkflow, &pb.SaveWorkflowRequest{Workflow: w})
	}
	memories := a.Command("memory list", workflowArg)
	query := memories.String("query", "", "search Markdown")
	token := memories.String("page-token", "", "continue listing memories")
	memories.Run = func(ctx context.Context, id string) (proto.Message, error) {
		return sandapi.Unary(ctx, client(a).ListMemory, &pb.ListMemoryRequest{WorkflowId: id, Query: *query, PageToken: *token})
	}
	memory := a.Command("memory save", workflowArg)
	markdown := memory.OptionalString("file", "Markdown file (default stdin, empty input deletes history)")
	rev := memory.Uint64("revision", 0, "current memory revision")
	memory.Run = func(ctx context.Context, id string) (proto.Message, error) {
		if *rev > math.MaxUint32 {
			return nil, sandcmd.Usage("invalid revision")
		}
		text, err := a.Read(ctx, *markdown)
		if err != nil {
			return nil, err
		}
		return sandapi.Unary(ctx, client(a).SaveMemory, &pb.SaveMemoryRequest{WorkflowId: id, Markdown: text, Revision: uint32(*rev)})
	}
}

func submit(a *sandcmd.App) {
	cmd := a.Command("run submit", "")
	var p sandapi.Program
	cmd.StringVar(&p.Name, "name", "", "program name")
	cmd.StringVar(&p.Input, "input-json", "", "JSON input")
	cmd.StringVar(&p.Vendor, "vendor", "", "default vendor (claude-code or openai-codex)")
	cmd.StringVar(&p.Profile, "profile", "", "legacy runner profile ID")
	cmd.StringVar(&p.RequestID, "request-id", "", "UUID v7 for retries")
	file := cmd.OptionalString("file", "TypeScript source file (default stdin)")
	wait := cmd.Bool("wait", false, "watch through completion")
	cmd.Run = func(ctx context.Context, _ string) (proto.Message, error) {
		if strings.TrimSpace(p.Name) == "" || p.Input != "" && !sandapi.ValidJSON(p.Input) || p.Vendor != "" && sandapi.FlowVendor(p.Vendor) == 0 {
			return nil, sandcmd.Usage("provide --name and valid input and vendor options")
		}
		source, err := a.Read(ctx, *file)
		if err != nil {
			return nil, err
		}
		p.Source = source
		m, err := p.Request(a.Org)
		if err != nil {
			return nil, sandcmd.Usage(err.Error())
		}
		r, err := sandapi.Unary(ctx, client(a).SubmitProgram, m)
		if err != nil || !*wait {
			return r, err
		}
		if r.GetRun().GetRunId() == "" {
			return nil, errors.New("submission returned no run ID")
		}
		return nil, watch(ctx, a, r.Run.RunId)
	}
}

func watch(ctx context.Context, a *sandcmd.App, id string) error {
	c := client(a)
	for {
		stream, err := c.WatchRun(ctx, connect.NewRequest(&pb.WatchRunRequest{RunId: id}))
		if err != nil {
			return err
		}
		for stream.Receive() {
			run := stream.Msg().GetRun()
			if run == nil {
				continue
			}
			if err := a.Print(run); err != nil {
				_ = stream.Close()
				return err
			}
			if run.Status == pb.Status_STATUS_SUCCEEDED || run.Status == pb.Status_STATUS_CANCELLED {
				return stream.Close()
			}
		}
		err = stream.Err()
		_ = stream.Close()
		if err != nil {
			return err
		}
		// The API rotates nonterminal watches. A new stream starts with current history.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
