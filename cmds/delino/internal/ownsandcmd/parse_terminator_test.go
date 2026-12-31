// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"io"
	"reflect"
	"testing"
)

func TestParseUntilTerminatorVersusFlagValue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		args       []string
		stopAfter  int
		want       []string
		wantOrg    string
		wantFmt    string
		terminated bool
	}{
		{"flag value dash dash does not end flags", []string{"--org", "--", "pos", "--output", "json"}, -1, []string{"pos"}, "--", "json", false},
		{"equals dash dash value", []string{"--org=--", "pos", "--output", "json"}, -1, []string{"pos"}, "--", "json", false},
		{"real terminator keeps later flags positional", []string{"pos", "--", "--output", "json"}, -1, []string{"pos", "--output", "json"}, "", "text", true},
		{"bool flag then terminator", []string{"--verbose", "--", "--output"}, -1, []string{"--output"}, "", "text", true},
		{"value dash dash then terminator", []string{"--org", "--", "--", "--output"}, -1, []string{"--output"}, "--", "text", true},
		{"stopAfter keeps terminator", []string{"id", "--", "ls", "--output"}, 2, []string{"id", "--", "ls", "--output"}, "", "text", true},
		{"stopAfter leaves a later terminator for the handler", []string{"org", "list", "--"}, 1, []string{"org", "list", "--"}, "", "text", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &app{env: Env{LookupEnv: func(string) (string, bool) { return "", false }, Stderr: io.Discard}}
			a.g.format.value = "text"
			fs := a.newFlags("test")
			got, terminated, err := a.parseUntil(fs, tc.args, tc.stopAfter)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("positional = %v, want %v", got, tc.want)
			}
			if terminated != tc.terminated {
				t.Errorf("terminated = %t, want %t", terminated, tc.terminated)
			}
			if a.g.org != tc.wantOrg || a.g.format.value != tc.wantFmt {
				t.Errorf("org=%q format=%q, want %q %q", a.g.org, a.g.format.value, tc.wantOrg, tc.wantFmt)
			}
		})
	}
}
