// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"os"
	"path/filepath"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// removeVMFiles removes a VM directory and, only after the removal succeeded,
// releases the cap-event entry of its console log. Call it after the console
// log was closed, so that no writer adds the entry again. A directory that
// stays keeps its log and its entry, so a reopened file does not log the cap
// event a second time.
func removeVMFiles(dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	vmruntime.ForgetCappedLog(filepath.Join(dir, consoleFile))
	return nil
}
