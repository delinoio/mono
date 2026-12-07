// SPDX-License-Identifier: Apache-2.0

package sandrun

import "testing"

func TestParseProcStatState(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		stat    string
		want    byte
		wantErr bool
	}{
		{name: "sleeping", stat: "123 (sh) S 1 123 123 0 -1 4194560", want: 'S'},
		{name: "running", stat: "123 (sh) R 1 123 123 0 -1 4194560", want: 'R'},
		{name: "zombie", stat: "123 (sh) Z 1 123 123 0 -1 4194560", want: 'Z'},
		{name: "dead", stat: "123 (sh) X 1 123 123 0 -1 4194560", want: 'X'},
		{name: "command with spaces", stat: "123 (my proc) Z 1 123", want: 'Z'},
		{name: "command with closing parenthesis", stat: "123 (a) Z b) S 1 123", want: 'S'},
		{name: "command with nested parentheses", stat: "123 ((sd-pam)) Z 1 123\n", want: 'Z'},
		{name: "empty", stat: "", wantErr: true},
		{name: "no terminator", stat: "123 (sh S 1", wantErr: true},
		{name: "no state", stat: "123 (sh)", wantErr: true},
		{name: "multi-letter state", stat: "123 (sh) SZ 1", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseProcStatState(tt.stat)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseProcStatState(%q) error = %v, want error %v", tt.stat, err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("parseProcStatState(%q) = %q, want %q", tt.stat, got, tt.want)
			}
		})
	}
}

func TestProcStateExited(t *testing.T) {
	t.Parallel()
	for state, want := range map[byte]bool{
		'Z': true, 'X': true, 'S': false, 'R': false, 'D': false, 'T': false, 't': false, 'I': false, '?': false,
	} {
		if got := procStateExited(state); got != want {
			t.Errorf("procStateExited(%q) = %v, want %v", state, got, want)
		}
	}
}
