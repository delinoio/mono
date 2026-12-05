// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import "context"

// FailCreateUnsentForTest runs the guarded transition that ends a sandbox
// whose create command never reached the agent, for tests of package
// api_test.
func (s *Service) FailCreateUnsentForTest(ctx context.Context, sandboxID string) error {
	return s.failCreateUnsent(ctx, sandboxID)
}

// FailCreateRejectedForTest runs the guarded transition that ends a sandbox
// whose create the agent rejected, for tests of package api_test.
func (s *Service) FailCreateRejectedForTest(ctx context.Context, sandboxID string) error {
	return s.failCreateRejected(ctx, sandboxID)
}
