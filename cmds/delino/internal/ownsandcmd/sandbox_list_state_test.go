// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"strings"
	"testing"

	ownsand "github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestSandboxListValidatesStateBeforeSetup(t *testing.T) {
	t.Parallel()

	const wantUsage = "--state must be queued, creating, running, paused, deleting, deleted, failed or unreachable"

	for _, tc := range []struct {
		name string
		// signedIn keeps the API key; otherwise the profile has no credentials.
		signedIn bool
		// noOrg removes the organization from the environment.
		noOrg bool
		args  []string
	}{
		{name: "no credentials with organization", args: []string{"sandbox", "list", "--state", "bogus"}},
		{name: "no credentials and no organization", noOrg: true, args: []string{"sandbox", "list", "--state", "bogus"}},
		{name: "signed in", signedIn: true, args: []string{"sandbox", "list", "--state", "bogus"}},
		{name: "unspecified state name", args: []string{"sandbox", "list", "--state", "unspecified"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			if !tc.signedIn {
				delete(r.env, ownsand.EnvAPIKey)
			}
			if tc.noOrg {
				delete(r.env, ownsand.EnvOrganization)
			}
			res := r.run(append([]string{"--no-color"}, tc.args...)...)
			if res.code != ExitUsage {
				t.Fatalf("exit code = %d, want %d: %+v", res.code, ExitUsage, res)
			}
			if !strings.Contains(res.stderr, wantUsage) {
				t.Errorf("stderr misses %q:\n%s", wantUsage, res.stderr)
			}
			if got := r.f.callNames(); len(got) != 0 {
				t.Errorf("API calls = %v, want none", got)
			}
		})
	}
}

func TestSandboxListSendsStateFilter(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		args []string
		want *ownsandv1.SandboxState
	}{
		{name: "queued", args: []string{"--state", "queued"}, want: ptr(ownsandv1.SandboxState_SANDBOX_STATE_QUEUED)},
		{name: "running", args: []string{"--state", "running"}, want: ptr(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)},
		{name: "upper case", args: []string{"--state", "PAUSED"}, want: ptr(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)},
		{name: "no filter", args: nil, want: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			res := r.run(append([]string{"sandbox", "list", "--no-color"}, tc.args...)...)
			if res.code != ExitOK {
				t.Fatalf("%+v", res)
			}
			r.f.mu.Lock()
			reqs := r.f.listSandboxRequests
			r.f.mu.Unlock()
			if len(reqs) != 1 {
				t.Fatalf("ListSandboxes requests = %d, want 1", len(reqs))
			}
			req := reqs[0]
			if req.GetOrganizationId() != r.f.org {
				t.Errorf("organization = %q, want %q", req.GetOrganizationId(), r.f.org)
			}
			switch {
			case tc.want == nil && req.State != nil:
				t.Errorf("state = %v, want unset", req.GetState())
			case tc.want != nil && (req.State == nil || *req.State != *tc.want):
				t.Errorf("state = %v, want %v", req.State, *tc.want)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }
