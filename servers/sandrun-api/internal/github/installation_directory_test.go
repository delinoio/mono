// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi/githubfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

type installationDirectory struct {
	api.Directory
	admission productaccess.Grant
	user      string

	mu       sync.Mutex
	checks   int
	recheck  productaccess.Grant
	replyErr error
}

func (d *installationDirectory) Check(_ context.Context, user, org string) (productaccess.Grant, error) {
	if user != d.user || org != d.admission.OrganizationID {
		return productaccess.Grant{}, productaccess.ErrDenied
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.checks++
	if d.checks == 1 {
		return d.admission, nil
	}
	return d.recheck, d.replyErr
}

func (d *installationDirectory) Membership(context.Context, string, string) (productaccess.Membership, error) {
	return productaccess.Membership{ID: d.admission.MembershipID}, nil
}

func (d *installationDirectory) setRecheck(grant productaccess.Grant, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.checks, d.recheck, d.replyErr = 0, grant, err
}

func (d *installationDirectory) checkCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.checks
}

func TestGitHubInstallationWritesRecheckDirectoryGrant(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"link", "update", "unlink"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			org := testenv.Org{ID: api.NewID(), Admin: "alice", Owner: "alice"}
			grant := productaccess.Grant{OrganizationID: org.ID, MembershipID: api.NewID(), Name: "Shared organization",
				Created: time.Now(), Role: accountsv1.ProductRole_PRODUCT_ROLE_ADMIN}
			directory := &installationDirectory{admission: grant, recheck: grant, user: org.Admin}
			w := &ghWorld{org: org, gh: githubfake.New(time.Now), ghLogs: &testenv.SafeBuffer{}}
			t.Cleanup(w.gh.Server.Close)
			w.env = testenv.New(t, testenv.WithLayerOptions(layers.Options{GitHub: w.githubOptions(time.Now)}, &layers.Layers{}),
				func(opts *app.Options) { opts.Directory = directory })
			w.env.StopBackground()
			var id string
			if operation != "link" {
				id = w.link(t, 501, "acme").GetInstallationId()
			} else {
				w.gh.AddInstallation(501, "acme", "Organization", "octo")
			}
			client := w.env.User(org.Admin).GitHub
			before, auditsBefore := readGitHubInstallationState(t, w)
			member := grant
			member.Role = accountsv1.ProductRole_PRODUCT_ROLE_MEMBER
			rejoined := grant
			rejoined.MembershipID = api.NewID()
			owner := grant
			owner.Owner = true
			for _, tc := range []struct {
				name  string
				grant productaccess.Grant
				err   error
				code  connect.Code
			}{
				{name: "grant revoked", err: productaccess.ErrDenied, code: connect.CodeNotFound},
				{name: "role demoted", grant: member, code: connect.CodePermissionDenied},
				{name: "membership replaced", grant: rejoined, code: connect.CodeNotFound},
				{name: "directory unavailable", err: productaccess.ErrUnavailable, code: connect.CodeUnavailable},
				{name: "owner allowed", grant: owner},
			} {
				t.Run(tc.name, func(t *testing.T) {
					ctx := t.Context()
					var link *connect.Request[sandrunv1.LinkGitHubInstallationRequest]
					if operation == "link" {
						_, link = newGitHubLinkAttempt(t, ctx, w, org, 501, "directory-check-code")
					}
					lookups := w.gh.Calls("get_installation")
					groups := w.gh.Calls("list_runner_groups")
					directory.setRecheck(tc.grant, tc.err)
					var err error
					switch operation {
					case "link":
						_, err = client.LinkGitHubInstallation(ctx, link)
					case "update":
						_, err = client.UpdateGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.UpdateGitHubInstallationRequest{
							OrganizationId: org.ID, InstallationId: id, GithubRunnerGroupId: 7,
						}))
					case "unlink":
						_, err = client.UnlinkGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.UnlinkGitHubInstallationRequest{
							OrganizationId: org.ID, InstallationId: id,
						}))
					}
					if calls := directory.checkCount(); calls != 2 {
						t.Fatalf("Accounts checks = %d, want one for admission and one before the write", calls)
					}
					directory.setRecheck(grant, nil)
					after, auditsAfter := readGitHubInstallationState(t, w)
					if tc.code == 0 {
						if err != nil || proto.Equal(before, after) || auditsAfter != auditsBefore+1 {
							t.Fatalf("authorized %s = %v, installations %v -> %v, audits %d -> %d", operation, err, before, after, auditsBefore, auditsAfter)
						}
						return
					}
					wantCode(t, operation, err, tc.code)
					if !proto.Equal(before, after) || auditsAfter != auditsBefore {
						t.Fatalf("denied %s changed installations or audits: %v (%d audits) -> %v (%d audits)", operation, before, auditsBefore, after, auditsAfter)
					}
					if w.gh.Calls("get_installation") != lookups || w.gh.Calls("delete_runner") != 0 {
						t.Fatalf("denied %s called GitHub during the write phase", operation)
					}
					if operation != "unlink" && w.gh.Calls("list_runner_groups") != groups+1 {
						t.Fatalf("denied %s did not perform the preparatory GitHub listing", operation)
					}
				})
			}
		})
	}
}
