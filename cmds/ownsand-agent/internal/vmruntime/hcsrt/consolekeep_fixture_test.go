// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// consoleLogsDir is the diagnostic directory of the configured fixture state
// parent that keeps the console logs of the fixture VMs. It is outside every
// fixture state directory, so startup reconciliation never covers its entries.
const consoleLogsDir = "console-logs"

// keepConsoleLogs hard-links each console.log below vmsDir into keepDir, so
// that the log stays after its VM directory is removed. A link names the same
// file, so it also holds the later output, including that of the VM stop.
// It looks for new logs until the test ends, because the runtime itself removes
// the directory of a failed create before the fixture gets control. A log that
// exists for less than consoleLogPoll can be missed. Call it before the
// cleanups that remove VMs are registered, so that it ends after them.
func keepConsoleLogs(t *testing.T, vmsDir, keepDir string) {
	t.Helper()
	if err := os.MkdirAll(keepDir, 0o700); err != nil {
		t.Fatal(err)
	}
	kept, failed := map[string]bool{}, map[string]error{}
	look := func() {
		// The VM directory does not exist before the first create, and a
		// VM directory without a console log has nothing to keep.
		entries, _ := os.ReadDir(vmsDir)
		for _, entry := range entries {
			src := filepath.Join(vmsDir, entry.Name(), "console.log")
			switch err := linkConsoleLog(src, keepDir, entry.Name()); {
			case err == nil:
				kept[src] = true
			case !errors.Is(err, fs.ErrNotExist):
				failed[src] = err
			}
		}
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			look()
			select {
			case <-stop:
				return
			case <-time.After(consoleLogPoll):
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
		look()
		for src, err := range failed {
			// A removal in progress can fail a look at a log that is
			// already kept, which is no loss.
			if !kept[src] {
				t.Errorf("keep %s: %v", src, err)
			}
		}
	})
}

// linkConsoleLog hard-links src into dir as name.log, unless dir already holds
// a link to that file. A later log of the same sandbox, such as after a
// memory-state restore, gets the next free number.
func linkConsoleLog(src, dir, name string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	dst := filepath.Join(dir, name+".log")
	for n := 2; ; n++ {
		existing, err := os.Stat(dst)
		if errors.Is(err, fs.ErrNotExist) {
			return os.Link(src, dst)
		}
		if err != nil {
			return err
		}
		if os.SameFile(info, existing) {
			return nil
		}
		dst = filepath.Join(dir, fmt.Sprintf("%s.%d.log", name, n))
	}
}
