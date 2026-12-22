// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import "time"

// SetNextConfirmationWaitForTest replaces the clock of the next PauseSandbox or
// ResumeSandbox confirmation wait: expired decides whether the deadline passed,
// timer is the expiry signal of the waiting call, and observe runs after the
// deadline is installed and before the call reads the result and the timer.
func (s *Service) SetNextConfirmationWaitForTest(expired func() bool, timer <-chan time.Time, observe func()) {
	s.nextConfirmationWait.Store(&commandConfirmationWait{expired: expired, timer: timer, observe: observe})
}

// SetCommandDeliveryGateForTest makes gate receive the delivery of each later
// command result instead of running it. deliver reports whether the waiting
// call accepted the result.
func (s *Service) SetCommandDeliveryGateForTest(gate func(deliver func() bool)) {
	s.commandDeliveryGate.Store(&gate)
}
