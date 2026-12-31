// SPDX-License-Identifier: Apache-2.0

package codex

import "testing"

func TestDisplayCommand(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, command, want string
	}{
		{"single quotes", `/bin/sh -c 'cat a'`, `cat a`},
		{"escaped apostrophe", `bash -lc 'printf '\''%s\n'\'' value'`, `printf '%s\n' value`},
		{"double quotes", `zsh -lc "printf '%s\n' \"\$value\""`, `printf '%s\n' "$value"`},
		{"escaped space", `sh -c cat\ a`, `cat a`},
		{"multiline pipeline", "/bin/bash -lc 'cat a | wc -l\nprintf done'", "cat a | wc -l\nprintf done"},
		{"unclosed quote", `/bin/bash -lc 'cat a`, `/bin/bash -lc 'cat a`},
		{"dangling escape", `sh -c cat\`, `sh -c cat\`},
		{"extra argument", `sh -c 'cat a' label`, `sh -c 'cat a' label`},
		{"outer pipeline", `sh -c 'cat a'|wc`, `sh -c 'cat a'|wc`},
		{"outer comment", `sh -c 'cat a' # comment`, `sh -c 'cat a' # comment`},
		{"outer newline", "sh -c\n'cat a'", "sh -c\n'cat a'"},
		{"expansion", `sh -c "$SCRIPT"`, `sh -c "$SCRIPT"`},
		{"empty script", `sh -c ''`, `sh -c ''`},
		{"unrecognized shell", `/bin/fish -c 'cat a'`, `/bin/fish -c 'cat a'`},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := displayCommand(test.command); got != test.want {
				t.Errorf("displayCommand(%q) = %q, want %q", test.command, got, test.want)
			}
		})
	}
}
