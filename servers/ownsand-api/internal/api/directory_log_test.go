// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

type directoryLogAccounts struct {
	accountsv1connect.UnimplementedProductAccessServiceHandler
	code   connect.Code
	member string
}

func (a directoryLogAccounts) CheckProductAccess(context.Context, *connect.Request[accounts.CheckProductAccessRequest]) (*connect.Response[accounts.CheckProductAccessResponse], error) {
	if a.code != 0 {
		return nil, connect.NewError(a.code, errors.New("accounts-secret-detail"))
	}
	return connect.NewResponse(&accounts.CheckProductAccessResponse{
		MembershipId: a.member,
		Name:         "Studio",
		Role:         accounts.ProductRole_PRODUCT_ROLE_ADMIN,
		Owner:        true,
		CreateTime:   timestamppb.Now(),
	}), nil
}

func directoryLogEnv(t *testing.T, failToken bool, code connect.Code) *testenv.Env {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(accountsv1connect.NewProductAccessServiceHandler(directoryLogAccounts{code: code, member: newUUID(t)}))
	mux.HandleFunc("/token", func(writer http.ResponseWriter, _ *http.Request) {
		if failToken {
			writer.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(writer, `{"access_token":"test-token","expires_in":3600,"token_type":"Bearer"}`)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	directory := productaccess.New(server.URL, server.URL+"/token", "client", "client-secret", accounts.Product_PRODUCT_OWNSAND)
	return testenv.New(t, func(opts *app.Options) { opts.Directory = directory })
}

func directoryLogRecords(t *testing.T, logs, message string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("parse log line %q: %v", line, err)
		}
		if record["msg"] == message {
			records = append(records, record)
		}
	}
	return records
}

func TestSharedDirectoryFailureLogs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	cases := []struct {
		name        string
		failToken   bool
		accounts    connect.Code
		outcome     string
		code        string
		wantRPC     connect.Code
		wantMessage string
	}{
		{
			name:        "denied",
			accounts:    connect.CodeNotFound,
			outcome:     "denied",
			code:        connect.CodeNotFound.String(),
			wantRPC:     connect.CodeNotFound,
			wantMessage: "organization not found",
		},
		{
			name:        "accounts error",
			accounts:    connect.CodeInternal,
			outcome:     "unavailable",
			code:        connect.CodeInternal.String(),
			wantRPC:     connect.CodeUnavailable,
			wantMessage: "organization directory unavailable",
		},
		{
			name:        "token fetch",
			failToken:   true,
			outcome:     "unavailable",
			code:        string(productaccess.CodeTokenFetch),
			wantRPC:     connect.CodeUnavailable,
			wantMessage: "organization directory unavailable",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			org := newUUID(t)
			env := directoryLogEnv(t, tc.failToken, tc.accounts)
			_, err := env.User("alice").Organization.GetOrganization(ctx, connect.NewRequest(&pb.GetOrganizationRequest{OrganizationId: org}))
			if connect.CodeOf(err) != tc.wantRPC {
				t.Fatalf("RPC code = %v, want %v: %v", connect.CodeOf(err), tc.wantRPC, err)
			}
			var status *connect.Error
			if !errors.As(err, &status) || status.Message() != tc.wantMessage {
				t.Fatalf("RPC message = %v, want %q", err, tc.wantMessage)
			}
			records := directoryLogRecords(t, env.Logs.String(), "ownsand_directory_check_failed")
			if len(records) != 1 {
				t.Fatalf("check failure records = %d, want 1: %v", len(records), records)
			}
			record := records[0]
			if record["level"] != "WARN" || record["operation"] != "check" || record["organization_id"] != org ||
				record["outcome"] != tc.outcome || record["code"] != tc.code {
				t.Fatalf("check failure record = %v", record)
			}
			if _, ok := record["error"]; ok {
				t.Fatalf("check failure record carries an error field: %v", record)
			}
			logs := env.Logs.String()
			for _, forbidden := range []string{"accounts-secret-detail", "client-secret", "test-token"} {
				if strings.Contains(logs, forbidden) {
					t.Fatalf("logs contain %q", forbidden)
				}
			}
		})
	}
	t.Run("success", func(t *testing.T) {
		t.Parallel()
		org := newUUID(t)
		env := directoryLogEnv(t, false, 0)
		response, err := env.User("alice").Organization.GetOrganization(ctx, connect.NewRequest(&pb.GetOrganizationRequest{OrganizationId: org}))
		if err != nil {
			t.Fatal(err)
		}
		if response.Msg.GetOrganization().GetCallerRole() != pb.Role_ROLE_OWNER {
			t.Fatalf("caller role = %v", response.Msg.GetOrganization().GetCallerRole())
		}
		if records := directoryLogRecords(t, env.Logs.String(), "ownsand_directory_check_failed"); len(records) != 0 {
			t.Fatalf("successful check wrote records: %v", records)
		}
	})
}

// blockingRecheckDirectory blocks a check until its context ends, so the
// recheck pass budget can expire while the caller context stays alive.
type blockingRecheckDirectory struct {
	*testDirectory
	block   atomic.Bool
	once    sync.Once
	entered chan struct{}
}

func (d *blockingRecheckDirectory) Check(ctx context.Context, user, org string) (productaccess.Grant, error) {
	if d.block.Load() {
		d.once.Do(func() { close(d.entered) })
		<-ctx.Done()
		return productaccess.Grant{}, ctx.Err()
	}
	return d.testDirectory.Check(ctx, user, org)
}

func (d *blockingRecheckDirectory) Activate(context.Context, string, string) error {
	return nil
}

func TestSharedStreamAccessPassDeadlineLog(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var directory *blockingRecheckDirectory
	env, d := sharedEnv(t, func(opts *app.Options) {
		directory = &blockingRecheckDirectory{
			testDirectory: opts.Directory.(*testDirectory),
			entered:       make(chan struct{}),
		}
		opts.Directory = directory
		opts.Timing.DirectoryPass = 200 * time.Millisecond
	})
	owner := env.User("alice")
	if _, err := owner.Billing.GetBillingStatus(ctx, connect.NewRequest(&pb.GetBillingStatusRequest{OrganizationId: d.org})); err != nil {
		t.Fatal(err)
	}
	env.AllowBilling(ctx, d.org)
	_, agent := setupAgent(t, env, &testenv.Org{ID: d.org, OwnerClient: owner}, nil)
	agent.ConnectRelay(serveExec)
	created, err := owner.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(d.org)))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, owner, d.org, id, pb.SandboxState_SANDBOX_STATE_RUNNING)
	if _, err := owner.DataPath.OpenSession(ctx, connect.NewRequest(&pb.OpenSessionRequest{OrganizationId: d.org, SandboxId: id, SdpOffer: "v=0"})); err != nil {
		t.Fatal(err)
	}
	if env.App.Plane.OpenSessionCount() != 1 {
		t.Fatalf("open sessions = %d, want 1", env.App.Plane.OpenSessionCount())
	}
	directory.block.Store(true)
	env.App.Plane.CheckStreams(ctx)
	if env.App.Plane.OpenSessionCount() != 0 {
		t.Fatalf("sessions retained after pass deadline = %d", env.App.Plane.OpenSessionCount())
	}
	records := directoryLogRecords(t, env.Logs.String(), "ownsand_stream_access_lost")
	if len(records) != 1 {
		t.Fatalf("stream access loss records = %d, want 1: %v", len(records), records)
	}
	record := records[0]
	if record["organization_id"] != d.org || record["principal_id"] != "alice" || record["reason"] != "pass_deadline" {
		t.Fatalf("stream access loss record = %v", record)
	}
	if code, ok := record["code"].(string); !ok || code == "" {
		t.Fatalf("stream access loss code = %v, want a non-empty code", record["code"])
	}
	if failed := directoryLogRecords(t, env.Logs.String(), "ownsand_directory_check_failed"); len(failed) != 0 {
		t.Fatalf("expired pass wrote check failure records: %v", failed)
	}
}
