// SPDX-License-Identifier: FSL-1.1-ALv2

package api

// OrderLockContentionForTest returns how many attempts to take a sandbox
// ordering lock found it held by another holder, so a test can tell that a
// request waits for the lock (it polls and holds no connection between
// attempts, so PostgreSQL shows no waiter).
func (s *Service) OrderLockContentionForTest() int64 { return s.orderSlots.contended.Load() }
