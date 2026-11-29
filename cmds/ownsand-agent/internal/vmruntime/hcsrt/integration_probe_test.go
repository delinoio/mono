// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func execSucceeded(exited *ownsandv1.ExecExited) bool {
	code, ok := exited.GetStatus().(*ownsandv1.ExecExited_ExitCode)
	return ok && code != nil && code.ExitCode == 0
}

func TestExecSucceeded(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		exited *ownsandv1.ExecExited
		want   bool
	}{
		{name: "zero exit", exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}, want: true},
		{name: "nonzero exit", exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 7}}},
		{name: "signal", exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_Signal{Signal: 15}}},
		{name: "unset status", exited: &ownsandv1.ExecExited{}},
		{name: "missing terminal event"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := execSucceeded(tt.exited); got != tt.want {
				t.Fatalf("execSucceeded(%v) = %t, want %t", tt.exited, got, tt.want)
			}
		})
	}
}
