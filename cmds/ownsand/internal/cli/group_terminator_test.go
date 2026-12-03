// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

// TestOptionTerminatorAroundCommandGroup covers a standalone "--" before the
// command group, between the group and its subcommand, after the subcommand,
// with no subcommand after it, and as a flag value.
func TestOptionTerminatorAroundCommandGroup(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		args       []string
		wantCode   int
		wantStderr string
	}{
		{"before the group", []string{"--", "org", "create"}, ExitUsage, "--name is required"},
		{"between group and subcommand", []string{"org", "--", "create"}, ExitUsage, "--name is required"},
		{"after the subcommand", []string{"org", "create", "--"}, ExitUsage, "--name is required"},
		{"no subcommand after the terminator", []string{"org", "--"}, ExitUsage, "ownsand org needs a subcommand: "},
		{"unknown subcommand after the terminator", []string{"org", "--", "nope"}, ExitUsage, `unknown command "org" "nope"`},
		{"flag parsing stays off after the terminator", []string{"org", "--", "create", "--name", "acme"}, ExitUsage, "usage: ownsand org create [flags]"},
		{"second terminator is a subcommand", []string{"--", "org", "--", "create"}, ExitUsage, `unknown command "org" "--"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newRunner(t)
			res := r.run(tc.args...)
			if res.code != tc.wantCode || !strings.Contains(res.stderr, tc.wantStderr) {
				t.Fatalf("%v: got %+v, want exit %d with stderr containing %q", tc.args, res, tc.wantCode, tc.wantStderr)
			}
			if res.stdout != "" || len(r.f.callNames()) != 0 {
				t.Fatalf("%v: got stdout %q and RPCs %v, want none", tc.args, res.stdout, r.f.callNames())
			}
		})
	}

	t.Run("terminator as a flag value", func(t *testing.T) {
		t.Parallel()

		// "--" after --name is the organization name, not a terminator, so
		// the create handler runs and calls the RPC.
		r := newRunner(t)
		res := r.run("org", "create", "--name", "--")
		if strings.Contains(res.stderr, "--name is required") || strings.Contains(res.stderr, "unknown command") ||
			!strings.Contains(res.stderr, "CreateOrganization") {
			t.Fatalf("got %+v, want the create handler to reach CreateOrganization", res)
		}
	})
}
