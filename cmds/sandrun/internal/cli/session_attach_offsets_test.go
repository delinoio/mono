// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"

	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestSessionAttachOffsets(t *testing.T) {
	t.Parallel()
	const procedure = sandrunv1connect.DevSessionServiceAttachDevSessionExecProcedure
	for _, tc := range []struct {
		name     string
		flag     string
		negative bool
	}{
		{"negative stdout offset", "--stdout-offset=-1", true},
		{"negative stderr offset", "--stderr-offset=-1", true},
		{"zero stdout offset", "--stdout-offset=0", false},
		{"positive stderr offset", "--stderr-offset=5", false},
	} {
		for _, output := range []string{"text", "json"} {
			t.Run(tc.name+" "+output, func(t *testing.T) {
				t.Parallel()
				f := newFixture(t)
				f.env[EnvAPIKey] = f.srv.APIKey
				f.env[EnvOrganization] = f.org
				r := f.run("", "--output", output, "session", "attach", tc.flag, "s", "e")
				calls := f.srv.Calls(procedure)
				if !tc.negative {
					if calls != 1 || r.code == ExitUsage {
						t.Fatalf("exit = %d, calls = %d, want the request to reach the server without a usage error", r.code, calls)
					}
					return
				}
				name := strings.SplitN(strings.TrimPrefix(tc.flag, "--"), "=", 2)[0]
				if r.code != ExitUsage || r.stdout != "" || !strings.Contains(r.stderr, "--"+name+" must not be negative") {
					t.Errorf("result = %#v, want exit %d, empty stdout and a diagnostic naming --%s", r, ExitUsage, name)
				}
				if calls != 0 {
					t.Errorf("AttachDevSessionExec calls = %d, want 0", calls)
				}
			})
		}
	}
}
