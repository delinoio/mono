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

// SetSandboxConfirmationDeliveryGateForTest defers pause and resume result
// delivery for sandboxID. The create can still be delivering its result after
// its RUNNING state becomes visible. Other results keep their normal delivery.
func (s *Service) SetSandboxConfirmationDeliveryGateForTest(sandboxID string, gate func(deliver func() bool)) {
	handle := func(info commandInfo, deliver func() bool) {
		if info.sandboxID == sandboxID && (info.kind == cmdPauseSandbox || info.kind == cmdResumeSandbox) {
			gate(deliver)
			return
		}
		deliver()
	}
	s.commandDeliveryGate.Store(&handle)
}
