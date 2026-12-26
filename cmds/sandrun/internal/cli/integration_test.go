// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

func TestIntegrationUpdateVendorSettingsFlags(t *testing.T) {
	cursor := sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR
	devin := sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN
	claude := sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE
	for _, tc := range []struct {
		name    string
		vendor  sandrunv1.AgentVendor
		flags   []string
		wantErr string
		want    *sandrunv1.UpdateAgentIntegrationRequest
	}{
		{name: "cursor rejects outpost", vendor: cursor, flags: []string{"--outpost-name", "outpost", "--credentials-stdin"}, wantErr: "--outpost-name applies only to devin"},
		{name: "devin rejects pool", vendor: devin, flags: []string{"--pool-name", "pool", "--credentials-stdin"}, wantErr: "--pool-name applies only to cursor"},
		{name: "claude rejects every update", vendor: claude, flags: []string{"--name", "new"}, wantErr: "SandRun no longer runs Claude Code sessions"},
		{name: "nothing to update", vendor: cursor, wantErr: "nothing to update"},
		{name: "cursor pool", vendor: cursor, flags: []string{"--pool-name", "pool"}, want: &sandrunv1.UpdateAgentIntegrationRequest{
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"settings"}},
			Settings:   &sandrunv1.UpdateAgentIntegrationRequest_Cursor{Cursor: &sandrunv1.CursorSettings{PoolName: "pool"}},
		}},
		{name: "devin outpost", vendor: devin, flags: []string{"--outpost-name", "outpost"}, want: &sandrunv1.UpdateAgentIntegrationRequest{
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"settings"}},
			Settings:   &sandrunv1.UpdateAgentIntegrationRequest_Devin{Devin: &sandrunv1.DevinSettings{OutpostName: "outpost"}},
		}},
		{name: "name only", vendor: cursor, flags: []string{"--name", "new"}, want: &sandrunv1.UpdateAgentIntegrationRequest{
			Name: "new", UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name"}},
		}},
		{name: "name and pool", vendor: cursor, flags: []string{"--name", "new", "--pool-name", "pool"}, want: &sandrunv1.UpdateAgentIntegrationRequest{
			Name: "new", UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name", "settings"}},
			Settings: &sandrunv1.UpdateAgentIntegrationRequest_Cursor{Cursor: &sandrunv1.CursorSettings{PoolName: "pool"}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIntegrationFixture(t, tc.vendor)
			args := append([]string{"integration", "update", integrationTestID}, tc.flags...)
			r := f.run(t, args, unreadIntegrationCredentials{t})
			wantRequests := []proto.Message{&sandrunv1.GetAgentIntegrationRequest{
				OrganizationId: integrationTestOrg, AgentIntegrationId: integrationTestID,
			}}
			if tc.want != nil {
				tc.want.OrganizationId, tc.want.AgentIntegrationId = integrationTestOrg, integrationTestID
				wantRequests = append(wantRequests, tc.want)
			}
			checkIntegrationResult(t, r, tc.wantErr)
			f.checkRequests(t, wantRequests...)
		})
	}
}

func TestIntegrationCreateVendorSettingsFlags(t *testing.T) {
	for _, tc := range []struct {
		name    string
		vendor  string
		flags   []string
		wantErr string
	}{
		{name: "cursor rejects outpost", vendor: "cursor", flags: []string{"--outpost-name", "outpost"}, wantErr: "--outpost-name applies only to devin"},
		{name: "devin rejects pool", vendor: "devin", flags: []string{"--pool-name", "pool"}, wantErr: "--pool-name applies only to cursor"},
		{name: "codex rejects outpost", vendor: "openai-codex", flags: []string{"--outpost-name="}, wantErr: "--outpost-name applies only to devin"},
		{name: "cursor rejects both flags", vendor: "cursor", flags: []string{"--pool-name", "pool", "--outpost-name", "outpost"}, wantErr: "--outpost-name applies only to devin"},
		{name: "claude code is not a vendor", vendor: "claude-code", wantErr: "vendor"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIntegrationFixture(t, sandrunv1.AgentVendor_AGENT_VENDOR_UNSPECIFIED)
			args := append([]string{"integration", "create", "--vendor", tc.vendor, "--name", "new"}, tc.flags...)
			r := f.run(t, args, unreadIntegrationCredentials{t})
			checkIntegrationResult(t, r, tc.wantErr)
			f.checkRequests(t)
		})
	}
}

func TestIntegrationUpdateCredentialsFileFlag(t *testing.T) {
	vendor := sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
	const secret = "synthetic-environment-key"
	path := filepath.Join(t.TempDir(), "credentials.json")
	if err := os.WriteFile(path, []byte(`{"environment_key":"`+secret+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	read := &sandrunv1.GetAgentIntegrationRequest{OrganizationId: integrationTestOrg, AgentIntegrationId: integrationTestID}
	for _, tc := range []struct {
		name    string
		flags   []string
		wantErr string
		// want is the update request after the read, or nil when the command sends only the read.
		want *sandrunv1.UpdateAgentIntegrationRequest
		// noRPC marks a usage error that the CLI reports before any RPC.
		noRPC bool
	}{
		{name: "empty value with name", flags: []string{"--credentials-file=", "--name", "x"}, wantErr: "--credentials-file requires a nonempty path", noRPC: true},
		{name: "empty value alone", flags: []string{"--credentials-file="}, wantErr: "--credentials-file requires a nonempty path", noRPC: true},
		{name: "empty separate value", flags: []string{"--credentials-file", ""}, wantErr: "--credentials-file requires a nonempty path", noRPC: true},
		{name: "empty value with stdin", flags: []string{"--credentials-file=", "--credentials-stdin"}, wantErr: "--credentials-file requires a nonempty path", noRPC: true},
		{name: "omitted", flags: []string{"--name", "x"}, want: &sandrunv1.UpdateAgentIntegrationRequest{
			Name: "x", UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name"}},
		}},
		{name: "nonempty with stdin", flags: []string{"--credentials-file", path, "--credentials-stdin"}, wantErr: "pass only one of --credentials-file and --credentials-stdin", noRPC: true},
		{name: "nonempty", flags: []string{"--credentials-file", path}, want: &sandrunv1.UpdateAgentIntegrationRequest{
			UpdateMask:  &fieldmaskpb.FieldMask{Paths: []string{"credentials"}},
			Credentials: &sandrunv1.UpdateAgentIntegrationRequest_OpenaiCodexCredentials{OpenaiCodexCredentials: &sandrunv1.OpenAiCodexCredentials{EnvironmentKey: secret}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIntegrationFixture(t, vendor)
			args := append([]string{"integration", "update", integrationTestID}, tc.flags...)
			r := f.run(t, args, unreadIntegrationCredentials{t})
			checkIntegrationResult(t, r, tc.wantErr)
			if tc.noRPC {
				f.checkRequests(t)
				return
			}
			tc.want.OrganizationId, tc.want.AgentIntegrationId = integrationTestOrg, integrationTestID
			f.checkRequests(t, read, tc.want)
		})
	}
}

func TestIntegrationCredentialInputSize(t *testing.T) {
	const limit = 1 << 20
	const secret = "synthetic-environment-key"
	const jsonInput = `{"environment_key":"` + secret + `"}`
	atLimit := jsonInput + strings.Repeat(" ", limit-len(jsonInput))
	credentials := &sandrunv1.OpenAiCodexCredentials{EnvironmentKey: secret}
	vendor := sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX

	for _, tc := range []struct {
		name    string
		input   string
		file    bool
		wantErr string
	}{
		{name: "small stdin", input: jsonInput},
		{name: "exact limit stdin", input: atLimit},
		{name: "oversized stdin", input: atLimit + "x", wantErr: "exceeds the 1 MiB limit"},
		{name: "oversized file", input: atLimit + " ", file: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fileArgs []string
			if tc.file {
				path := filepath.Join(t.TempDir(), "credentials.json")
				if err := os.WriteFile(path, []byte(tc.input), 0o600); err != nil {
					t.Fatal(err)
				}
				fileArgs = []string{"--credentials-file", path}
			}

			t.Run("create", func(t *testing.T) {
				f := newIntegrationFixture(t, vendor)
				args := append([]string{"integration", "create", "--vendor", "openai-codex", "--name", "new"}, fileArgs...)
				var stdin io.Reader = strings.NewReader(tc.input)
				if tc.file {
					stdin = unreadIntegrationCredentials{t}
				}
				r := f.run(t, args, stdin)
				if strings.Contains(r.stdout+r.stderr, secret) {
					t.Fatal("the integration credential was printed")
				}
				checkIntegrationResult(t, r, tc.wantErr)
				if tc.wantErr != "" {
					f.checkRequests(t)
					return
				}
				f.checkRequests(t, &sandrunv1.CreateAgentIntegrationRequest{
					OrganizationId: integrationTestOrg, Name: "new", Vendor: vendor,
					Settings:    &sandrunv1.CreateAgentIntegrationRequest_OpenaiCodex{OpenaiCodex: &sandrunv1.OpenAiCodexSettings{}},
					Credentials: &sandrunv1.CreateAgentIntegrationRequest_OpenaiCodexCredentials{OpenaiCodexCredentials: credentials},
				})
			})

			t.Run("update", func(t *testing.T) {
				f := newIntegrationFixture(t, vendor)
				args := []string{"integration", "update", integrationTestID}
				var stdin io.Reader = strings.NewReader(tc.input)
				if tc.file {
					args = append(args, fileArgs...)
					stdin = unreadIntegrationCredentials{t}
				} else {
					args = append(args, "--credentials-stdin")
				}
				r := f.run(t, args, stdin)
				if strings.Contains(r.stdout+r.stderr, secret) {
					t.Fatal("the integration credential was printed")
				}
				checkIntegrationResult(t, r, tc.wantErr)
				read := &sandrunv1.GetAgentIntegrationRequest{OrganizationId: integrationTestOrg, AgentIntegrationId: integrationTestID}
				if tc.wantErr != "" {
					f.checkRequests(t, read)
					return
				}
				f.checkRequests(t, read, &sandrunv1.UpdateAgentIntegrationRequest{
					OrganizationId: integrationTestOrg, AgentIntegrationId: integrationTestID,
					UpdateMask:  &fieldmaskpb.FieldMask{Paths: []string{"credentials"}},
					Credentials: &sandrunv1.UpdateAgentIntegrationRequest_OpenaiCodexCredentials{OpenaiCodexCredentials: credentials},
				})
			})
		})
	}
}

const (
	integrationTestOrg = "test-org"
	integrationTestID  = "test-integration"
)

type integrationFixture struct {
	url string
	mu  sync.Mutex
	rpc []proto.Message
}

func newIntegrationFixture(t *testing.T, vendor sandrunv1.AgentVendor) *integrationFixture {
	t.Helper()
	f := &integrationFixture{}
	integration := &sandrunv1.AgentIntegration{AgentIntegrationId: integrationTestID, Vendor: vendor}
	handler := connect.UnaryInterceptorFunc(func(_ connect.UnaryFunc) connect.UnaryFunc {
		return func(_ context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			msg := req.Any().(proto.Message)
			f.rpc = append(f.rpc, msg)
			switch msg.(type) {
			case *sandrunv1.GetAgentIntegrationRequest:
				return connect.NewResponse(&sandrunv1.GetAgentIntegrationResponse{Integration: integration}), nil
			case *sandrunv1.CreateAgentIntegrationRequest:
				return connect.NewResponse(&sandrunv1.CreateAgentIntegrationResponse{Integration: integration}), nil
			case *sandrunv1.UpdateAgentIntegrationRequest:
				return connect.NewResponse(&sandrunv1.UpdateAgentIntegrationResponse{Integration: integration}), nil
			default:
				return nil, connect.NewError(connect.CodeUnimplemented, nil)
			}
		}
	})
	_, service := sandrunv1connect.NewAgentIntegrationServiceHandler(sandrunv1connect.UnimplementedAgentIntegrationServiceHandler{}, connect.WithInterceptors(handler))
	srv := httptest.NewUnstartedServer(service)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

func (f *integrationFixture) run(t *testing.T, args []string, stdin io.Reader) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := map[string]string{
		EnvAPIURL: f.url, EnvOrganization: integrationTestOrg, EnvAPIKey: "fake-sandrun-key",
		EnvConfigDir: filepath.Join(t.TempDir(), "config"), EnvNoColor: "1",
	}
	code := Run(t.Context(), Env{
		Args: args, Stdin: stdin, Stdout: &stdout, Stderr: &stderr,
		LookupEnv: func(k string) (string, bool) { v, ok := env[k]; return v, ok },
	})
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func (f *integrationFixture) checkRequests(t *testing.T, want ...proto.Message) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.rpc) != len(want) {
		t.Fatalf("got %d RPCs, want %d: %v", len(f.rpc), len(want), f.rpc)
	}
	for i, request := range f.rpc {
		if !proto.Equal(request, want[i]) {
			t.Errorf("request %d = %v, want %v", i, request, want[i])
		}
	}
}

func checkIntegrationResult(t *testing.T, r result, wantErr string) {
	t.Helper()
	if wantErr == "" {
		if r.code != 0 {
			t.Fatalf("exit = %d, want 0: %s", r.code, r.stderr)
		}
		return
	}
	if r.code != ExitUsage || !strings.Contains(r.stderr, wantErr) {
		t.Fatalf("exit = %d, stderr = %q, want %d and %q", r.code, r.stderr, ExitUsage, wantErr)
	}
}

type unreadIntegrationCredentials struct{ t *testing.T }

func (r unreadIntegrationCredentials) Read([]byte) (int, error) {
	r.t.Error("the CLI read credentials from standard input")
	return 0, io.EOF
}

func TestIntegrationCreateEmptyCredentialsFile(t *testing.T) {
	vendor := sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
	for _, tc := range []struct {
		name  string
		flags []string
	}{
		{name: "equals form", flags: []string{"--credentials-file="}},
		{name: "separate value", flags: []string{"--credentials-file", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIntegrationFixture(t, vendor)
			args := append([]string{"integration", "create", "--vendor", "openai-codex", "--name", "new"}, tc.flags...)
			r := f.run(t, args, unreadIntegrationCredentials{t})
			checkIntegrationResult(t, r, "--credentials-file requires a nonempty path")
			f.checkRequests(t)
		})
	}

	t.Run("omitted reads standard input", func(t *testing.T) {
		f := newIntegrationFixture(t, vendor)
		args := []string{"integration", "create", "--vendor", "openai-codex", "--name", "new"}
		r := f.run(t, args, strings.NewReader(`{"environment_key":"synthetic-environment-key"}`))
		checkIntegrationResult(t, r, "")
		f.checkRequests(t, &sandrunv1.CreateAgentIntegrationRequest{
			OrganizationId: integrationTestOrg, Vendor: vendor, Name: "new",
			Settings: &sandrunv1.CreateAgentIntegrationRequest_OpenaiCodex{OpenaiCodex: &sandrunv1.OpenAiCodexSettings{}},
			Credentials: &sandrunv1.CreateAgentIntegrationRequest_OpenaiCodexCredentials{
				OpenaiCodexCredentials: &sandrunv1.OpenAiCodexCredentials{EnvironmentKey: "synthetic-environment-key"},
			},
		})
	})
}
