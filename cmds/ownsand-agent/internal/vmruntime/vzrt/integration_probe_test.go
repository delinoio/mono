// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"fmt"
	"strings"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func execSucceeded(exited *ownsandv1.ExecExited) bool {
	code, ok := exited.GetStatus().(*ownsandv1.ExecExited_ExitCode)
	return ok && code != nil && code.ExitCode == 0
}

func checkMacOSMarker(step, out string, exited *ownsandv1.ExecExited) error {
	if out != "state\n" || !execSucceeded(exited) {
		return fmt.Errorf("%s marker read failed: output %q, terminal event %v", step, out, exited)
	}
	return nil
}

func TestCheckMacOSMarker(t *testing.T) {
	for _, tc := range []struct {
		name   string
		out    string
		exited *ownsandv1.ExecExited
		wantOK bool
	}{
		{
			name:   "explicit zero exit",
			out:    "state\n",
			exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}},
			wantOK: true,
		},
		{
			name:   "nonzero exit",
			out:    "state\n",
			exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 7}},
		},
		{
			name:   "signal",
			out:    "state\n",
			exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_Signal{Signal: 15}},
		},
		{
			name:   "unset status",
			out:    "state\n",
			exited: &ownsandv1.ExecExited{},
		},
		{
			name:   "missing terminal event",
			out:    "state\n",
			exited: nil,
		},
		{
			name:   "wrong marker",
			out:    "wrong\n",
			exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, step := range []string{"after resume", "after cold boot"} {
				t.Run(step, func(t *testing.T) {
					err := checkMacOSMarker(step, tc.out, tc.exited)
					if tc.wantOK {
						if err != nil {
							t.Fatalf("checkMacOSMarker() error = %v", err)
						}
						return
					}
					if err == nil {
						t.Fatal("checkMacOSMarker() succeeded for an invalid result")
					}
					for _, want := range []string{step, fmt.Sprintf("%q", tc.out), fmt.Sprint(tc.exited)} {
						if !strings.Contains(err.Error(), want) {
							t.Errorf("checkMacOSMarker() error = %q, want it to contain %q", err, want)
						}
					}
				})
			}
		})
	}
}

func checkMacOSNoneInterfaces(out string, exited *ownsandv1.ExecExited, guestMAC string) error {
	if !execSucceeded(exited) {
		return fmt.Errorf("NONE sandbox ifconfig -a failed: terminal event %q, output %q", exited, out)
	}
	if strings.Contains(out, guestMAC) {
		return fmt.Errorf("NONE sandbox has a network device: %q", out)
	}
	return nil
}
