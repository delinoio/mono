// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"fmt"
	"testing"

	"connectrpc.com/connect"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
)

// listPageLimitItems is one more than the 50 pages of 100 items that the
// GitHub client reads, so the last permitted page is full and GitHub reports
// more items.
const listPageLimitItems = 5001

// TestLinkGitHubInstallationListPageLimit checks that a user installation
// list that exceeds the client's page limit is reported as unavailable, not
// as a missing installation, and writes no installation.
func TestLinkGitHubInstallationListPageLimit(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	const linkedID = 1
	// GitHub reports more installations than the 50 pages the client reads.
	// The truncated list may or may not hold the requested installation, so
	// the link must fail either way instead of trusting the partial list.
	w.gh.AddInstallation(linkedID, "acme", "Organization", "octo")
	for id := int64(listPageLimitItems); id > linkedID; id-- {
		w.gh.AddInstallation(id, fmt.Sprintf("org-%d", id), "Organization", "octo")
	}
	client, req := newGitHubLinkAttempt(t, t.Context(), w, w.org, linkedID, "page-limit-code")
	_, err := client.LinkGitHubInstallation(t.Context(), req)
	wantCode(t, "link with an incomplete installation list", err, connect.CodeUnavailable)
	var count int
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM github_installations").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("installation rows after the failed link: got %d, want 0", count)
	}
}

// TestRunnerGroupListPageLimit checks that a runner-group list that exceeds
// the client's page limit makes the list and update RPCs unavailable and
// leaves the stored runner group unchanged.
func TestRunnerGroupListPageLimit(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	linked := w.link(t, 1, "acme")
	admin := w.env.User(w.org.Admin).GitHub
	// Replace the fake's installation to give it the long group list.
	inst := w.gh.AddInstallation(1, "acme", "Organization", "octo")
	w.gh.Update(func() {
		inst.Groups = nil
		for id := int64(1); id <= listPageLimitItems; id++ {
			inst.Groups = append(inst.Groups, githubapi.RunnerGroup{ID: id, Name: fmt.Sprintf("group-%d", id), Default: id == 1})
		}
	})

	_, err := admin.ListGitHubRunnerGroups(t.Context(), connect.NewRequest(&sandrunv1.ListGitHubRunnerGroupsRequest{
		OrganizationId: w.org.ID, InstallationId: linked.GetInstallationId()}))
	wantCode(t, "list with an incomplete runner-group list", err, connect.CodeUnavailable)
	// Group 1 is within the first page, so only the pagination error can make
	// the update fail.
	_, err = admin.UpdateGitHubInstallation(t.Context(), connect.NewRequest(&sandrunv1.UpdateGitHubInstallationRequest{
		OrganizationId: w.org.ID, InstallationId: linked.GetInstallationId(), GithubRunnerGroupId: 2}))
	wantCode(t, "update with an incomplete runner-group list", err, connect.CodeUnavailable)

	var groupID int64
	var groupName string
	if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT github_runner_group_id, runner_group_name
		FROM github_installations WHERE installation_id = $1`, linked.GetInstallationId()).Scan(&groupID, &groupName); err != nil {
		t.Fatal(err)
	}
	if groupID != linked.GetGithubRunnerGroupId() || groupName != linked.GetRunnerGroupName() {
		t.Fatalf("stored runner group after the failed update: got %d %q, want %d %q", groupID, groupName, linked.GetGithubRunnerGroupId(), linked.GetRunnerGroupName())
	}
}
