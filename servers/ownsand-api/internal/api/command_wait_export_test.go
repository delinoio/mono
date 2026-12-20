// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import "time"

// SetNextCommandWaitForTest makes the result wait of the next PauseSandbox or
// ResumeSandbox command that reaches it last d instead of Timing.CommandWait.
// The wait consumes the override, so later commands keep the normal wait. A
// test uses it to expire one deliberately unanswered command quickly while the
// other commands of the same fixture keep the normal budget.
func (s *Service) SetNextCommandWaitForTest(d time.Duration) { s.nextCommandWait.Store(&d) }

// NextCommandWaitPendingForTest reports whether the override that
// SetNextCommandWaitForTest set was not consumed yet.
func (s *Service) NextCommandWaitPendingForTest() bool { return s.nextCommandWait.Load() != nil }
