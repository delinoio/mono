// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import "context"

// ExpireCommandsForTest runs the command expiry pass synchronously.
func (s *Service) ExpireCommandsForTest(ctx context.Context) {
	s.expireCommands(ctx)
}
