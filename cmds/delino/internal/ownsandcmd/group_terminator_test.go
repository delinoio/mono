// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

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
		{"before the group", []string{"--", "api-key", "create"}, ExitUsage, "--name is required"},
		{"between group and subcommand", []string{"api-key", "--", "create"}, ExitUsage, "--name is required"},
		{"after the subcommand", []string{"api-key", "create", "--"}, ExitUsage, "--name is required"},
		{"no subcommand after the terminator", []string{"api-key", "--"}, ExitUsage, "delino ownsand api-key needs a subcommand: "},
		{"unknown subcommand after the terminator", []string{"api-key", "--", "nope"}, ExitUsage, `unknown command "api-key" "nope"`},
		{"flag parsing stays off after the terminator", []string{"api-key", "--", "create", "--name", "acme"}, ExitUsage, "usage: delino ownsand api-key create [flags]"},
		{"second terminator is a subcommand", []string{"--", "api-key", "--", "create"}, ExitUsage, `unknown command "api-key" "--"`},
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

		r := newRunner(t)
		res := r.run("--output", "json", "api-key", "create", "--name", "--")
		if res.code != ExitOK || !strings.Contains(res.stdout, `"name":"--"`) {
			t.Fatalf("expected two hyphens as the API key name, got %+v", res)
		}
	})
}
