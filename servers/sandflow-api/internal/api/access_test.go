// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
)

type directoryFixture struct {
	member, organization  string
	checkErr, activateErr error
}

func (directory *directoryFixture) Check(_ context.Context, user, organization string) (productaccess.Grant, error) {
	if organization != directory.organization || user != "owner" {
		return productaccess.Grant{}, productaccess.ErrDenied
	}
	return productaccess.Grant{MembershipID: directory.member, OrganizationID: organization}, directory.checkErr
}

func (directory *directoryFixture) Activate(_ context.Context, organization, member string) error {
	if organization != directory.organization || member != directory.member {
		return productaccess.ErrDenied
	}
	return directory.activateErr
}

func scoped[Message any](organization string, message *Message) *connect.Request[Message] {
	req := request(message)
	req.Header().Set(productaccess.OrganizationHeader, organization)
	return req
}

func TestOrganizationAccess(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	workflow := validDefinition(t)
	org := workflow.OrganizationId
	directory := &directoryFixture{organization: org, member: id(t)}
	billing := &testBilling{}
	service := &Service{DB: database(t), Access: directory, Billing: billing}
	api := client(t, service)
	if _, err := api.ListWorkflows(ctx, scoped("", &v1.ListWorkflowsRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("missing organization: %v", err)
	}
	wrong := validDefinition(t)
	wrong.OrganizationId = id(t)
	if _, err := api.SaveWorkflow(ctx, scoped(org, &v1.SaveWorkflowRequest{Workflow: wrong})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("wrong execution organization: %v", err)
	}
	if err := service.activate(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("activated before saving: %v", err)
	}
	saved, err := api.SaveWorkflow(ctx, scoped(org, &v1.SaveWorkflowRequest{Workflow: workflow}))
	if err != nil {
		t.Fatal(err)
	}
	directory.activateErr = productaccess.ErrUnavailable
	if err := service.activate(ctx); !errors.Is(err, productaccess.ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := service.DB.Pool.Exec(ctx, "UPDATE pending_activations SET retry_at=now()"); err != nil {
		t.Fatal(err)
	}
	directory.activateErr = nil
	if err := service.activate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := service.activate(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("acknowledged activation was retried: %v", err)
	}
	start := &v1.StartRunRequest{WorkflowId: saved.Msg.Workflow.WorkflowId, RequestId: id(t)}
	run, err := api.StartRun(ctx, scoped(org, start))
	if err != nil {
		t.Fatal(err)
	}
	billing.err = errors.New("billing unavailable")
	if _, err := api.StartRun(ctx, scoped(org, &v1.StartRunRequest{WorkflowId: start.WorkflowId, RequestId: id(t)})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("admitted unpaid work: %v", err)
	}
	if retry, err := api.StartRun(ctx, scoped(org, start)); err != nil || retry.Msg.Run.RunId != run.Msg.Run.RunId {
		t.Fatalf("lost committed delivery: %v", err)
	}
	billing.err = nil
	directory.checkErr = productaccess.ErrDenied
	if _, err := api.GetRun(ctx, scoped(org, &v1.GetRunRequest{RunId: run.Msg.Run.RunId})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("revoked membership: %v", err)
	}
	directory.checkErr = productaccess.ErrUnavailable
	if _, err := api.ListWorkflows(ctx, scoped(org, &v1.ListWorkflowsRequest{})); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("directory outage: %v", err)
	}
	directory.checkErr = nil
	directory.member = id(t)
	list, err := api.ListWorkflows(ctx, scoped(org, &v1.ListWorkflowsRequest{}))
	if err != nil || len(list.Msg.Workflows) != 0 {
		t.Fatalf("rejoined member read old workflows: %v", err)
	}
	if _, err := api.GetRun(ctx, scoped(org, &v1.GetRunRequest{RunId: run.Msg.Run.RunId})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("rejoined member read old run: %v", err)
	}
	if _, err := api.StartRun(ctx, scoped(org, start)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("rejoined member started old workflow: %v", err)
	}
}

func TestStartRequiresV7DeliveryID(t *testing.T) {
	t.Parallel()
	c := client(t, &Service{DB: database(t)})
	w := create(t, c)
	for _, requestID := range []string{"0191baab-7179-45ec-a104-9cc1645730ca", "0191BAAB-7179-75EC-A104-9CC1645730CA"} {
		if _, err := c.StartRun(t.Context(), request(&v1.StartRunRequest{WorkflowId: w.WorkflowId, RequestId: requestID})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("accepted noncanonical delivery ID %q: %v", requestID, err)
		}
	}
}
