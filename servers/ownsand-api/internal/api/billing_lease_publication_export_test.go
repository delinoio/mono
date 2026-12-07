// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

// SendScheduledPauseForTest sends a pause command of a scheduled billing pass
// that captured period, through the path that the pass uses (sendBillingCommand).
func (s *Service) SendScheduledPauseForTest(ctx context.Context, conn *hub.Conn, period *lease.Period, sandboxID string) error {
	_, err := s.sendBillingCommand(ctx, conn, period, commandInfo{kind: cmdPauseSandbox, orgID: conn.OrganizationID, sandboxID: sandboxID},
		&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_PauseSandbox{PauseSandbox: &ownsandv1.PauseSandboxCommand{SandboxId: sandboxID}}})
	return err
}

// IsBillingLeaseEndedForTest reports whether err is the rejection of a send
// whose billing lease period ended.
func IsBillingLeaseEndedForTest(err error) bool { return errors.Is(err, errBillingLeaseEnded) }
