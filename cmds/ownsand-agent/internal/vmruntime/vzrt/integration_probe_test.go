// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"fmt"
	"strings"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func execSucceeded(exited *ownsandv1.ExecExited) bool {
	code, ok := exited.GetStatus().(*ownsandv1.ExecExited_ExitCode)
	return ok && code != nil && code.ExitCode == 0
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
