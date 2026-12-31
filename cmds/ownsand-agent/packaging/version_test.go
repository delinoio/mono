// SPDX-License-Identifier: FSL-1.1-ALv2

package packaging

import (
	"os"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

func TestRepairChecksPendingAndInstalledVersions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, status, installed, pending, executable string
		existing, allowed                            bool
	}{
		{"fresh", "", "", "", "", false, true},
		{"unknown existing service", "", "", "", "", true, false},
		{"same version", "0.10.1", "0.10.1", "", "0.10.1", true, true},
		{"CLI adoption", "0.9.9", "", "", "", true, true},
		{"older package than current agent", "0.11.0", "0.9.9", "", "", true, false},
		{"published after last status", "0.9.9", "", "", "0.10.2", true, false},
		{"pending self-update", "0.9.9", "", "0.11.0", "", true, false},
		{"damaged service registration", "", "1.0.0", "", "", false, false},
		{"malformed marker", "", "unknown", "", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, err := store.OpenForRead(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if tc.status != "" {
				if err := st.SaveStatus(map[string]string{"agent_version": tc.status}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.installed != "" {
				if err := os.WriteFile(st.Path("package-version"), []byte(tc.installed+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.pending != "" {
				_, err := st.UpdateAgent(func(a *store.AgentState) error {
					a.PendingUpdate = &store.PendingUpdate{TargetVersion: tc.pending}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			var observed []string
			if tc.executable != "" {
				observed = append(observed, tc.executable)
			}
			if err := CheckVersion(st, "0.10.1", tc.existing, observed...); (err == nil) != tc.allowed {
				t.Fatalf("allow = %t, error = %v", tc.allowed, err)
			}
		})
	}
}
