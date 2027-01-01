// SPDX-License-Identifier: FSL-1.1-ALv2

package packaging

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	setupScratchPrefix        = "setup-"
	setupScratchRetryInterval = 100 * time.Millisecond
)

// isSetupScratchName reports whether name is the base name of a temporary
// directory that Windows setup creates for its embedded executable.
func isSetupScratchName(name string) bool {
	digits, ok := strings.CutPrefix(name, setupScratchPrefix)
	if !ok || digits == "" {
		return false
	}
	for i := range len(digits) {
		if digits[i] < '0' || digits[i] > '9' {
			return false
		}
	}
	return true
}

// RemoveSetupScratchDirectories removes the setup scratch directories that an
// interrupted Windows setup left in the launcher directory: real directories
// (not symbolic links or junctions) named "setup-" followed by ASCII digits.
// It leaves every other entry in place.
//
// A failed removal is logged with the operation and path and does not stop
// the other removals. The cleanup returns the paths of the matching
// directories that remain. retryWait bounds how long one directory removal is
// retried after an error for which retryable returns true (nil disables
// retries). A nil logger uses slog.Default.
func RemoveSetupScratchDirectories(dir string, retryWait time.Duration, retryable func(error) bool, logger *slog.Logger) []string {
	if retryWait < 0 {
		retryWait = 0
	}
	if logger == nil {
		logger = slog.Default()
	}
	return setupScratchCleaner{
		retryWait: retryWait,
		retryable: retryable,
		logger:    logger,
		readDir:   os.ReadDir,
		lstat:     os.Lstat,
		remove:    os.RemoveAll,
		sleep:     time.Sleep,
		now:       time.Now,
	}.removeDirectories(dir)
}

// setupScratchCleaner holds the filesystem and clock operations of setup
// scratch cleanup so that tests can replace them.
type setupScratchCleaner struct {
	retryWait time.Duration
	retryable func(error) bool
	logger    *slog.Logger
	readDir   func(string) ([]os.DirEntry, error)
	lstat     func(string) (fs.FileInfo, error)
	remove    func(string) error
	sleep     func(time.Duration)
	now       func() time.Time
}

func (c setupScratchCleaner) removeDirectories(dir string) []string {
	entries, err := c.readDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			c.logger.Warn("setup scratch cleanup failed", "operation", "list", "path", dir, "error", err)
		}
		return nil
	}
	var leftovers []string
	for _, entry := range entries {
		name := entry.Name()
		if !isSetupScratchName(name) {
			continue
		}
		path := filepath.Join(dir, name)
		// The listing type can be stale or unknown, so inspect the entry
		// itself without following a symbolic link or junction.
		info, err := c.lstat(path)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				c.logger.Warn("setup scratch cleanup failed", "operation", "inspect", "path", path, "error", err)
			}
			continue
		}
		if !info.IsDir() {
			continue
		}
		if err := c.removeDirectory(path); err != nil {
			c.logger.Warn("setup scratch cleanup failed", "operation", "remove", "path", path, "error", err)
			leftovers = append(leftovers, path)
			continue
		}
		c.logger.Info("abandoned setup scratch directory removed", "path", path)
	}
	return leftovers
}

func (c setupScratchCleaner) removeDirectory(path string) error {
	start := c.now()
	for {
		err := c.remove(path)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if c.retryWait <= 0 || c.retryable == nil || !c.retryable(err) {
			return err
		}
		elapsed := c.now().Sub(start)
		if elapsed >= c.retryWait {
			return err
		}
		c.sleep(min(setupScratchRetryInterval, c.retryWait-elapsed))
	}
}
