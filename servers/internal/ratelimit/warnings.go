// SPDX-License-Identifier: FSL-1.1-ALv2

package ratelimit

import (
	"sync"
	"time"
)

const (
	// warningInterval is how long a key stays quiet after its warning.
	warningInterval = 10 * time.Second
	// maxWarningKeys bounds the number of keys in the warning state.
	maxWarningKeys = 4096
)

// Warnings limits the log records about rejected keys: one warning for each
// key every 10 seconds, for at most 4096 keys at a time. The zero value is
// ready to use.
type Warnings struct {
	mu        sync.Mutex
	quiet     map[string]time.Time
	nextSweep time.Time
}

// Allow reports whether the caller should log a warning for key, and if so
// keeps key quiet for the next interval. While the state is full, a key
// without an entry gets no warning. Expired entries leave the state at most
// once every interval.
func (w *Warnings) Allow(key string, now func() time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	t := now()
	if !t.Before(w.nextSweep) {
		for k, until := range w.quiet {
			if !t.Before(until) {
				delete(w.quiet, k)
			}
		}
		w.nextSweep = t.Add(warningInterval)
	}
	// Keep active entries when the state is full, so that their keys stay
	// quiet for the full interval.
	if t.Before(w.quiet[key]) || len(w.quiet) >= maxWarningKeys {
		return false
	}
	if w.quiet == nil {
		w.quiet = make(map[string]time.Time)
	}
	w.quiet[key] = t.Add(warningInterval)
	return true
}
