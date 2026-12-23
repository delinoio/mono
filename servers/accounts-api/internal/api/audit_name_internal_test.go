// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import "testing"

func TestAuditName(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, in, want string }{
		{"ordinary", "Platform team", "Platform team"},
		{"empty", "", ""},
		{"address only", "ops@example.com", auditEmailPlaceholder},
		{"address in text", "Billing for ops@example.com team", "Billing for " + auditEmailPlaceholder + " team"},
		{"two addresses", "a@example.com b@example.org", auditEmailPlaceholder + " " + auditEmailPlaceholder},
		{"punctuation in the same token", "(ops@example.com),", auditEmailPlaceholder},
		{"domain without a dot", "ops@localhost", auditEmailPlaceholder},
		{"upper case", "OPS@EXAMPLE.COM", auditEmailPlaceholder},
		{"non ASCII", "팀 담당자@예시.한국 청구", "팀 " + auditEmailPlaceholder + " 청구"},
		{"keeps white space", "a  b\tops@example.com", "a  b\t" + auditEmailPlaceholder},
		{"leading at sign is a handle", "@platform", "@platform"},
		{"trailing at sign", "platform@", "platform@"},
		{"lone at sign", "a @ b", "a @ b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := auditName(tt.in); got != tt.want {
				t.Errorf("auditName(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
