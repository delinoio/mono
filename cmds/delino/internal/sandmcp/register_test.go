// SPDX-License-Identifier: Apache-2.0

package sandmcp

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/delino/internal/codemode"
	"github.com/delinoio/mono/cmds/delino/internal/sandapi"
	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/signin/signintest"
	"github.com/delinoio/mono/go/uuidv7"
	own "github.com/delinoio/mono/protos/delino/ownsand/v1"
	oa "github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	crew "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	ca "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
	flow "github.com/delinoio/mono/protos/delino/sandflow/v1"
	fa "github.com/delinoio/mono/protos/delino/sandflow/v1/sandflowv1connect"
)

const (
	org     = "019c7baa-9d0a-7350-b591-11d3dc196f08"
	device  = "019c7baa-9d0a-7350-b591-11d3dc196f09"
	sandbox = "019c7baa-9d0a-7350-b591-11d3dc196f10"
)

func unary[I, O any](mux *http.ServeMux, path string, fn func(*I) *O) {
	mux.Handle(path, connect.NewUnaryHandler(path, func(_ context.Context, r *connect.Request[I]) (*connect.Response[O], error) {
		return connect.NewResponse(fn(r.Msg)), nil
	}))
}

func controlPlane(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	unary(mux, oa.DeviceServiceListDevicesProcedure, func(m *own.ListDevicesRequest) *own.ListDevicesResponse {
		if m.OrganizationId != org {
			t.Error(m)
		}
		return &own.ListDevicesResponse{Devices: []*own.Device{{DeviceId: device, HostLoad: &own.DeviceHostLoad{CpuBusyPerMille: new(uint32(120)), AvailableMemoryMib: new(int64(4096))}, Capabilities: &own.DeviceCapabilities{GuestOses: []own.GuestOs{own.GuestOs_GUEST_OS_LINUX}}, Limits: &own.DeviceLimits{VcpuCount: 4}, Allocation: &own.DeviceAllocation{VcpuTotalCount: new(int64(1))}}}}
	})
	unary(mux, oa.SandboxServiceCreateSandboxProcedure, func(m *own.CreateSandboxRequest) *own.CreateSandboxResponse {
		if m.OrganizationId != org || m.GetPlacement().GetDeviceId() != device || !uuidv7.Valid(m.IdempotencyKey) || m.Priority != own.SandboxPriority_SANDBOX_PRIORITY_HIGH || m.MaxQueueWait.AsDuration() != time.Minute || m.Labels["job"] != "test" || m.GetResources().GetVcpuCount() != 2 {
			t.Error(m)
		}
		return &own.CreateSandboxResponse{Sandbox: &own.Sandbox{SandboxId: sandbox, OrganizationId: org, State: own.SandboxState_SANDBOX_STATE_CREATING}}
	})
	unary(mux, oa.SandboxServiceGetSandboxProcedure, func(m *own.GetSandboxRequest) *own.GetSandboxResponse {
		if m.SandboxId != sandbox {
			t.Error(m)
		}
		return &own.GetSandboxResponse{Sandbox: &own.Sandbox{SandboxId: sandbox, OrganizationId: org, State: own.SandboxState_SANDBOX_STATE_RUNNING}}
	})
	unary(mux, oa.DataPathServiceAuthorizeRelayProcedure, func(m *own.AuthorizeRelayRequest) *own.AuthorizeRelayResponse {
		return &own.AuthorizeRelayResponse{GrantId: device, ExpireTime: timestamppb.New(time.Now().Add(time.Minute)), ExpiresIn: durationpb.New(time.Minute)}
	})
	const path = oa.RelayServiceExecProcedure
	mux.Handle(path, connect.NewServerStreamHandler(path, func(ctx context.Context, r *connect.Request[own.ExecRequest], stream *connect.ServerStream[own.ExecResponse]) error {
		if r.Msg.SandboxId != sandbox || r.Msg.Timeout.AsDuration() != 10*time.Second || r.Msg.Command[0] != "echo" {
			t.Error(r.Msg)
		}
		for _, event := range []*own.ExecEvent{
			{Event: &own.ExecEvent_Accepted{Accepted: &own.RequestAccepted{}}},
			{Event: &own.ExecEvent_Started{Started: &own.ExecStarted{ExecId: r.Msg.ExecId}}},
			{Event: &own.ExecEvent_Stdout{Stdout: &own.ExecOutput{Data: []byte("result")}}},
			{Event: &own.ExecEvent_Stderr{Stderr: &own.ExecOutput{Data: []byte("1234")}}},
			{Event: &own.ExecEvent_Exited{Exited: &own.ExecExited{Status: &own.ExecExited_ExitCode{ExitCode: 0}}}},
		} {
			if err := stream.Send(&own.ExecResponse{Event: event}); err != nil {
				return err
			}
		}
		return nil
	}))
	unary(mux, ca.SessionServiceCreateSessionProcedure, func(m *crew.CreateSessionRequest) *crew.CreateSessionResponse {
		if !uuidv7.Valid(m.ClientRequestId) || m.OrganizationId != org || m.ExistingSandboxId != sandbox || m.FirstMessage != "result" || m.PermissionMode != crew.PermissionMode_PERMISSION_MODE_ASK || m.GetSandboxSpec() != nil {
			t.Error(m)
		}
		return &crew.CreateSessionResponse{Session: &crew.Session{SessionId: "attached"}}
	})
	unary(mux, fa.WorkflowServiceSubmitProgramProcedure, func(m *flow.SubmitProgramRequest) *flow.SubmitProgramResponse {
		if m.OrganizationId != org || m.InputJson != `{"id":"attached"}` || !strings.Contains(m.Source, "crew.") || !uuidv7.Valid(m.RequestId) {
			t.Error(m)
		}
		return &flow.SubmitProgramResponse{Run: &flow.Run{RunId: "finished"}}
	})
	unary(mux, oa.WarmPoolServiceUpdateWarmPoolProcedure, func(m *own.UpdateWarmPoolRequest) *own.UpdateWarmPoolResponse {
		if m.WarmPoolId != "pool" || m.TargetCount == nil || *m.TargetCount != 0 || m.Labels == nil || len(m.Labels.Labels) != 0 || !m.ClearMaxTtl {
			t.Error(m)
		}
		return &own.UpdateWarmPoolResponse{WarmPool: &own.WarmPool{WarmPoolId: m.WarmPoolId}}
	})
	unary(mux, fa.WorkflowServiceListMemoryProcedure, func(m *flow.ListMemoryRequest) *flow.ListMemoryResponse {
		if m.WorkflowId != "workflow" || m.Query != "find" || m.PageToken != "page" {
			t.Error(m)
		}
		return &flow.ListMemoryResponse{Memories: []*flow.Memory{{Revision: 3}}}
	})
	unary(mux, fa.WorkflowServiceSaveMemoryProcedure, func(m *flow.SaveMemoryRequest) *flow.SaveMemoryResponse {
		if m.WorkflowId != "workflow" || m.Revision != 3 || m.Markdown != "new" {
			t.Error(m)
		}
		return &flow.SaveMemoryResponse{Memory: &flow.Memory{Revision: m.Revision + 1}}
	})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		svc := strings.Split(r.URL.Path, ".")[1]
		if r.Header.Get("Authorization") != "Bearer "+svc+"-private" {
			t.Errorf("credential mismatch at %s", r.URL.Path)
		}
		if svc != "ownsand" && r.Header.Get("Delino-Organization-Id") != org {
			t.Error("missing organization header")
		}
		mux.ServeHTTP(w, r)
	}))
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

func TestComposeSandOperations(t *testing.T) {
	t.Parallel()
	srv := controlPlane(t)
	logger := slog.New(slog.DiscardHandler)
	server := codemode.New("test", "", logger)
	dir := t.TempDir()
	env := map[string]string{signin.EnvConfigDir: dir, "OWNSAND_API_KEY": "ownsand-private", "SANDCREW_API_KEY": "sandcrew-private"}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	login := signin.New(signin.Options{LookupEnv: lookup})
	for _, svc := range []signin.Service{signin.OwnSand, signin.SandCrew, signin.SandFlow} {
		Register(server, sandapi.Config{Service: svc, Org: org, Origin: srv.URL, Login: login, Logger: logger, LookupEnv: lookup})
	}
	server.AddReceivingMiddleware(codemode.Wrap)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	call := func(tool, code string, fail bool) string {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: map[string]string{"code": code}})
		if err != nil {
			t.Fatal(err)
		}
		text := res.Content[0].(*mcp.TextContent).Text
		if res.IsError != fail || strings.Contains(text, "-private") {
			t.Fatalf("unexpected %s response: %.400s", tool, text)
		}
		return text
	}
	catalog := call("search", `() => ({tools})`, false)
	var defs struct{ Tools []mcp.Tool }
	if err := json.Unmarshal([]byte(catalog), &defs); err != nil || len(defs.Tools) != 34 {
		t.Fatal(err, len(defs.Tools))
	}
	for _, op := range defs.Tools {
		if op.InputSchema == nil || op.OutputSchema == nil {
			t.Fatal(op.Name)
		}
	}
	for _, want := range []string{"host_load", "sandbox_spec", "ownsand_exec", "sandcrew_create_session", "sandflow_submit_program", "workflow_id"} {
		if !strings.Contains(catalog, want) {
			t.Fatal(want)
		}
	}
	if msg := call("execute", `() => call("sandflow_list_workflows")`, true); !strings.Contains(msg, "delino login") {
		t.Fatal(msg)
	}
	call("execute", `() => call("ownsand_list_devices")`, false)
	// A later sign-in is visible to an already running server. The other
	// services continue using their own keys.
	signintest.NewLogto(t).SignIn(t, dir, map[string]string{signin.SandFlow.Resource: "sandflow-private"})
	got := call("execute", `async () => {
 const d = call("ownsand_list_devices").devices[0]
 if (d.new_work_paused !== false || d.host_load.cpu_busy_per_mille !== 120 ||
    d.host_load.available_memory_mib !== '4096' || d.limits.vcpu_count !== 4 ||
    !d.capabilities.guest_oses.length || !d.allocation) throw Error('load')
 const sb = call("ownsand_create_sandbox", {
    source:{base_image:"linux"}, resources:{vcpu_count:2,memory_mib:2048,disk_gib:20},
    idle_ttl:"30m",priority:"high",max_queue_wait:"1m",placement:{device_id:d.device_id},
    labels:{job:"test"},wait_seconds:3
 }).sandbox
 if (sb.state !== "SANDBOX_STATE_RUNNING") throw Error('state')
 const x = call("ownsand_exec",{sandbox_id:sb.sandbox_id,command:["echo"],timeout_seconds:10,max_output_bytes:7})
 if (x.running || !x.truncated || x.stderr!=="1" || x.exit_code!==0) throw Error('exec')
 const session = call("sandcrew_create_session",{
    existing_sandbox_id:sb.sandbox_id,vendor:"claude-code",permission_mode:"ask",first_message:x.stdout
 }).session
 const r = call("sandflow_submit_program",{
    name:"test",source:"export default async function run(input){return crew.send(input.id, 'ok')}",
    input_json:JSON.stringify({id:session.session_id})
 }).run
 return {id:r.run_id}
 }`, false)
	if got != `{"id":"finished"}` {
		t.Fatal(got)
	}
	got = call("execute", `() => {
    const pool = call("ownsand_update_pool", {warm_pool_id:"pool",target_count:0,labels:{},clear_max_ttl:true})
    const list = call("sandflow_list_memory",{workflow_id:"workflow",query:"find",page_token:"page"})
    const save = call("sandflow_save_memory",{workflow_id:"workflow",revision:list.memories[0].revision,markdown:"new"})
    return {pool:pool.warm_pool.warm_pool_id,revision:save.memory.revision}
 }`, false)
	if got != `{"pool":"pool","revision":4}` {
		t.Fatal(got)
	}
	for _, code := range []string{
		`() => call("ownsand_exec",{sandbox_id:"id",command:["cmd"],wait_seconds:51})`,
		`() => call("ownsand_exec",{sandbox_id:"id",command:["cmd"],max_output_bytes:-1})`,
		`() => call("sandcrew_create_session",{vendor:"claude-code",existing_sandbox_id:"id",runner_profile_id:"p"})`,
		`() => call("sandflow_list_workflows",{organization_id:"other"})`,
		`() => call("sandcrew_set_secret")`,
	} {
		call("execute", code, true)
	}
}
