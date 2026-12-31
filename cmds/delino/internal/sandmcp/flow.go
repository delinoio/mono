// SPDX-License-Identifier: Apache-2.0

package sandmcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/cmds/delino/internal/sandapi"
	pb "github.com/delinoio/mono/protos/delino/sandflow/v1"
	api "github.com/delinoio/mono/protos/delino/sandflow/v1/sandflowv1connect"
)

type runID struct {
	ID string `json:"run_id"`
}

type pageToken struct {
	Token string `json:"page_token,omitempty"`
}

type workflowPage struct {
	Workflow string `json:"workflow_id"`
	Token    string `json:"page_token,omitempty"`
}

type memoryPage struct {
	workflowPage
	Query string `json:"query,omitempty"`
}

type saveMemory struct {
	Workflow string `json:"workflow_id"`
	Markdown string `json:"markdown"`
	Revision uint32 `json:"revision" jsonschema:"current revision, zero for first save"`
}

func registerFlow(s *mcp.Server, c sandapi.Config) {
	client := api.NewWorkflowServiceClient(c, c.Origin)
	rpc(s, "sandflow_submit_program", "Submit inline TypeScript using sand.* and crew.* to SandFlow. Returns run history.", func(ctx context.Context, in sandapi.Program) (*pb.SubmitProgramResponse, error) {
		req, err := in.Request(c.Org)
		if err != nil {
			return nil, invalid(err)
		}
		return sandapi.Unary(ctx, client.SubmitProgram, req)
	})
	rpc(s, "sandflow_get_run", "Get a run and its steps.", func(ctx context.Context, in runID) (*pb.GetRunResponse, error) {
		return sandapi.Unary(ctx, client.GetRun, &pb.GetRunRequest{RunId: in.ID})
	})
	rpc(s, "sandflow_list_runs", "List runs for a workflow.", func(ctx context.Context, in workflowPage) (*pb.ListRunsResponse, error) {
		return sandapi.Unary(ctx, client.ListRuns, &pb.ListRunsRequest{WorkflowId: in.Workflow, PageToken: in.Token})
	})
	rpc(s, "sandflow_send_event", "Deliver JSON to matching waiting steps, optionally one step.", func(ctx context.Context, in sandapi.Event) (*pb.SendEventResponse, error) {
		req, err := in.Request()
		if err != nil {
			return nil, invalid(err)
		}
		return sandapi.Unary(ctx, client.SendEvent, req)
	})
	rpc(s, "sandflow_intervene", "Act on a step or cancel a run.", func(ctx context.Context, in sandapi.Intervention) (*pb.InterveneResponse, error) {
		req, err := in.Request()
		if err != nil {
			return nil, invalid(err)
		}
		return sandapi.Unary(ctx, client.Intervene, req)
	})
	rpc(s, "sandflow_list_workflows", "List saved workflow definitions.", func(ctx context.Context, in pageToken) (*pb.ListWorkflowsResponse, error) {
		return sandapi.Unary(ctx, client.ListWorkflows, &pb.ListWorkflowsRequest{PageToken: in.Token})
	})
	rpc(s, "sandflow_list_memory", "Search workflow memory revisions.", func(ctx context.Context, in memoryPage) (*pb.ListMemoryResponse, error) {
		return sandapi.Unary(ctx, client.ListMemory, &pb.ListMemoryRequest{WorkflowId: in.Workflow, PageToken: in.Token, Query: in.Query})
	})
	rpc(s, "sandflow_save_memory", "Save workflow memory. Empty Markdown deletes the revision history.", func(ctx context.Context, in saveMemory) (*pb.SaveMemoryResponse, error) {
		return sandapi.Unary(ctx, client.SaveMemory, &pb.SaveMemoryRequest{WorkflowId: in.Workflow, Revision: in.Revision, Markdown: in.Markdown})
	})
}
