// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	own "github.com/delinoio/mono/protos/delino/ownsand/v1"
	rpc "github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
)

// Run only the trusted fixture with the pinned guest CLI. The Rust worker
// still uses the public RPCs and has no local evaluation path.
func TestInlineProgramInOwnSand(t *testing.T) {
	t.Parallel()
	worker, sje := os.Getenv("SANDFLOW_TEST_WORKER"), os.Getenv("SANDFLOW_TEST_SJE")
	if worker == "" || sje == "" {
		t.Skip("set SANDFLOW_TEST_WORKER and SANDFLOW_TEST_SJE")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	d := database(t)
	member := id(t)
	api := client(t, &Service{DB: d, Access: testAccess{member: member}})
	m := inlineProgram(t)
	guest := id(t)
	m.InputJson = `{"sandboxId":"` + guest + `","text":"ok"}`
	m.Source = `export default async function run(input: { sandboxId: string, text: string }) {
      const devices = await sand.devices()
      if (devices[0].name !== "host") throw new Error("missing device")
      return (await sand.writeFile(input.sandboxId, "/note", input.text, {mode: 420})).bytesWritten
    }`
	started, err := api.SubmitProgram(ctx, request(m))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "workflow.ts")
	var mu sync.Mutex
	var writes, cleanups int
	grants := map[string]*own.AuthorizeRelayRequest{}
	f := &fixture{t: t, member: member}
	f.native = func(mux *http.ServeMux) {
		mux.Handle(rpc.DeviceServiceListDevicesProcedure, connect.NewUnaryHandler(rpc.DeviceServiceListDevicesProcedure, func(_ context.Context, r *connect.Request[own.ListDevicesRequest]) (*connect.Response[own.ListDevicesResponse], error) {
			return connect.NewResponse(&own.ListDevicesResponse{Devices: []*own.Device{{DeviceId: member, OrganizationId: r.Msg.OrganizationId, Name: "host", State: own.DeviceState_DEVICE_STATE_ONLINE}}}), nil
		}))
		mux.Handle(rpc.SandboxServiceCreateSandboxProcedure, connect.NewUnaryHandler(rpc.SandboxServiceCreateSandboxProcedure, func(_ context.Context, r *connect.Request[own.CreateSandboxRequest]) (*connect.Response[own.CreateSandboxResponse], error) {
			if r.Msg.OrganizationId != actor.OrganizationID || r.Msg.Source.GetBaseImage() != own.BaseImage_BASE_IMAGE_LINUX || r.Msg.MaxQueueWait == nil || r.Msg.Network.GetMode() != own.NetworkMode_NETWORK_MODE_NONE || !uuidv7.Valid(r.Msg.IdempotencyKey) {
				t.Error("unexpected SJE guest specification")
			}
			return connect.NewResponse(&own.CreateSandboxResponse{Sandbox: &own.Sandbox{OrganizationId: r.Msg.OrganizationId, SandboxId: r.Msg.IdempotencyKey, DeviceId: member, GuestOs: own.GuestOs_GUEST_OS_LINUX, State: own.SandboxState_SANDBOX_STATE_RUNNING}}), nil
		}))
		mux.Handle(rpc.SandboxServiceDeleteSandboxProcedure, connect.NewUnaryHandler(rpc.SandboxServiceDeleteSandboxProcedure, func(_ context.Context, r *connect.Request[own.DeleteSandboxRequest]) (*connect.Response[own.DeleteSandboxResponse], error) {
			mu.Lock()
			defer mu.Unlock()
			if r.Msg.SandboxId == guest {
				t.Error("deleted persistent sandbox")
			}
			cleanups++
			return connect.NewResponse(&own.DeleteSandboxResponse{}), nil
		}))
		mux.Handle(rpc.DataPathServiceAuthorizeRelayProcedure, connect.NewUnaryHandler(rpc.DataPathServiceAuthorizeRelayProcedure, func(_ context.Context, r *connect.Request[own.AuthorizeRelayRequest]) (*connect.Response[own.AuthorizeRelayResponse], error) {
			mu.Lock()
			defer mu.Unlock()
			if !uuidv7.Valid(r.Msg.AuthorizationId) || !uuidv7.Valid(r.Msg.OperationId) {
				t.Error("invalid relay identity")
			}
			grants[r.Msg.AuthorizationId] = r.Msg
			return connect.NewResponse(&own.AuthorizeRelayResponse{GrantId: r.Msg.AuthorizationId}), nil
		}))
		mux.Handle(rpc.RelayServiceWriteFileProcedure, connect.NewUnaryHandler(rpc.RelayServiceWriteFileProcedure, func(_ context.Context, r *connect.Request[own.WriteFileRequest]) (*connect.Response[own.WriteFileResponse], error) {
			mu.Lock()
			defer mu.Unlock()
			data := r.Msg
			if !bytes.Equal(grants[r.Header().Get("Ownsand-Relay-Grant-Id")].GetRequestDigest(), relaybinding.WriteFileDigest(data)) {
				t.Error("write grant mismatch")
			}
			if data.Path == scriptPath && data.Finish.GetMode() == 0600 {
				if err := os.WriteFile(path, data.Data, 0600); err != nil {
					return nil, err
				}
			} else if data.Path == "/note" && data.Finish.GetMode() == 0644 && string(data.Data) == "ok" && data.SandboxId == guest {
				writes++
			} else {
				t.Error("unexpected write")
			}
			return connect.NewResponse(&own.WriteFileResponse{WriteId: data.WriteId, Length: int64(len(data.Data)), Finished: true, SizeBytes: data.Finish.GetSizeBytes()}), nil
		}))
		mux.Handle(rpc.RelayServiceExecProcedure, connect.NewServerStreamHandler(rpc.RelayServiceExecProcedure, func(ctx context.Context, r *connect.Request[own.ExecRequest], stream *connect.ServerStream[own.ExecResponse]) error {
			mu.Lock()
			defer mu.Unlock()
			if !bytes.Equal(grants[r.Header().Get("Ownsand-Relay-Grant-Id")].GetRequestDigest(), relaybinding.ExecDigest(r.Msg)) || r.Msg.Timeout.AsDuration() != 30*time.Second || len(r.Msg.Command) != 3 || r.Msg.Command[0] != "/usr/local/bin/sje" {
				t.Error("exec grant or command mismatch")
			}
			out, err := exec.CommandContext(ctx, sje, "run", path).CombinedOutput()
			if err != nil {
				t.Errorf("SJE failed: %s", out)
				return err
			}
			if err := stream.Send(&own.ExecResponse{Event: &own.ExecEvent{Event: &own.ExecEvent_Stdout{Stdout: &own.ExecOutput{Data: out}}}}); err != nil {
				return err
			}
			return stream.Send(&own.ExecResponse{Event: &own.ExecEvent{Event: &own.ExecEvent_Exited{Exited: &own.ExecExited{Status: &own.ExecExited_ExitCode{ExitCode: 0}}}}})
		}))
	}
	origin := f.origin()
	cmd := exec.CommandContext(ctx, worker)
	cmd.Env = []string{"DATABASE_URL=" + d.Pool.Config().ConnConfig.ConnString(), "LOGTO_M2M_CLIENT_ID=client", "LOGTO_M2M_CLIENT_SECRET=fixture", "LOGTO_TOKEN_ENDPOINT=" + origin + "/token", "ACCOUNTS_API_URL=" + origin, "OWNSAND_API_URL=" + origin, "SANDRUN_API_URL=" + origin, "SANDCREW_API_URL=" + origin}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	watch, err := api.WatchRun(ctx, request(&v1.WatchRunRequest{RunId: started.Msg.Run.RunId}))
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	for watch.Receive() {
		run := watch.Msg().GetRun()
		if run == nil {
			continue
		}
		if run.Status == v1.Status_STATUS_PAUSED {
			t.Fatal(run.Error)
		}
		if run.Status == v1.Status_STATUS_SUCCEEDED {
			mu.Lock()
			defer mu.Unlock()
			if run.OutputJson != "2" || writes != 1 || cleanups != 3 || len(run.Steps) != 5 || run.Steps[3].Kind != v1.Kind_KIND_SANDBOX_WRITE_FILE {
				t.Fatalf("output %s writes %d cleanups %d", run.OutputJson, writes, cleanups)
			}
			return
		}
	}
	t.Fatal("inline run did not complete", watch.Err())
}
