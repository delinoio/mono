// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/internal/semver"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

// initialUpdateEvaluatedKey marks a reconciled channel that completed its
// latest required evaluation.
type initialUpdateEvaluatedKey struct{}

// releaseKey is the per-channel value of the last update decision queued.
type releaseKey struct{}

// These keys identify withdrawals under each policy mode. Target keys use
// the form "<version>/<recovery>".
const (
	holdWithdrawKey   = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD
	followWithdrawKey = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_FOLLOW_DEFAULT
)

func mayQueueUpdate(state ownsandv1.AgentUpdateState) bool {
	return state == ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_DOWNLOADING ||
		state == ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_PENDING_IDLE
}

// updateDecision is what the control plane sends a device for an update.
type updateDecision struct {
	// target is the version to install; empty when none is sent.
	target string
	// recovery marks the target as a revocation recovery.
	recovery bool
	// pinned marks the target as the version of an organization PIN that is
	// not a revocation recovery. A pinned target is sent also when it equals
	// the running version, because the agent may hold a queued update that
	// the command for the running version drops.
	pinned bool
	// withdrawal is the decision key when no recovery applies and policy
	// calls for withdrawing a queued update.
	withdrawal ownsandv1.AgentVersionPolicyMode
	offerID    string
}

// updateTarget computes the update decision of a device from the
// organization policy and the agent releases table. A revoked running or
// pinned version selects the platform default as a revocation recovery,
// regardless of HOLD or PIN. A PIN sends the pinned version even when it is
// lower than or equal to the running version. Under FOLLOW_DEFAULT the
// platform default is a target only when it is strictly newer than the
// running version, so a default that was rolled back never downgrades a
// healthy device. HOLD withdraws queued updates. FOLLOW_DEFAULT does so
// when it has no eligible target and the device may still hold an update.
func (s *Service) updateTarget(ctx context.Context, queries db.Querier, deviceID string) (updateDecision, error) {
	var orgID, running, offerID string
	var hostOS, arch, updateState int16
	err := queries.QueryRow(ctx, `SELECT organization_id::text, agent_version, host_os, arch, update_state, COALESCE(update_offer_id::text, '')
		FROM devices WHERE device_id = $1 AND state <> $2`, deviceID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED)).
		Scan(&orgID, &running, &hostOS, &arch, &updateState, &offerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return updateDecision{}, errDeviceRemoved
	}
	if err != nil {
		return updateDecision{}, err
	}
	policy, err := s.loadPolicy(ctx, queries, orgID)
	if err != nil {
		return updateDecision{}, err
	}
	// A signed catalog refresh replaces all releases in one transaction.
	// Read its default and both revocations in a single statement so a
	// recovery cannot select the old default after a new revocation.
	var def string
	var runningRevoked, pinnedRevoked bool
	err = queries.QueryRow(ctx, `SELECT
		COALESCE((SELECT version FROM agent_releases WHERE host_os = $1 AND arch = $2 AND is_default), ''),
		EXISTS (SELECT 1 FROM agent_releases WHERE host_os = $1 AND arch = $2 AND version = $3 AND revoked),
		EXISTS (SELECT 1 FROM agent_releases WHERE host_os = $1 AND arch = $2 AND version = $4 AND revoked)`,
		hostOS, arch, running, policy.GetPinnedVersion()).Scan(&def, &runningRevoked, &pinnedRevoked)
	if err != nil {
		return updateDecision{}, err
	}
	if runningRevoked {
		return updateDecision{target: def, recovery: true}, nil
	}
	switch policy.GetMode() {
	case ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_PIN:
		if pinnedRevoked {
			return updateDecision{target: def, recovery: true}, nil
		}
		return updateDecision{target: policy.GetPinnedVersion(), pinned: true}, nil
	case ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD:
		return updateDecision{withdrawal: holdWithdrawKey, offerID: offerID}, nil
	}
	var noTarget updateDecision
	if offerID != "" || mayQueueUpdate(ownsandv1.AgentUpdateState(updateState)) {
		noTarget = updateDecision{withdrawal: followWithdrawKey, offerID: offerID}
	}
	if def == "" {
		return noTarget, nil
	}
	cmp, err := semver.CompareStrings(def, running)
	if err != nil {
		// Without an order the server cannot tell an upgrade from a
		// downgrade, so it sends no ordinary default target.
		s.Logger.WarnContext(ctx, "agent_update_skipped", slog.String("device_id", deviceID),
			slog.String("reason", "version_not_comparable"), slog.String("default_version", def),
			slog.String("running_version", running), slog.Any("error", err))
		return noTarget, nil
	}
	if cmp <= 0 {
		return noTarget, nil
	}
	return updateDecision{target: def}, nil
}

// runUpdateEvaluations keeps update lookups and command enqueues out of the
// channel receive loop so it can continue processing heartbeats and grant acks.
func (s *Service) runUpdateEvaluations(conn *hub.Conn, log *slog.Logger) {
	ctx := conn.Context()
	for {
		select {
		case <-conn.Done():
			return
		case <-conn.UpdateEvaluationRequests():
			reasons := conn.TakeUpdateEvaluationReasons()
			if reasons == 0 {
				continue
			}
			if err := s.evaluateUpdate(ctx, conn, reasons); err != nil && ctx.Err() == nil {
				heartbeatRequested := reasons&(hub.UpdateEvaluationHeartbeat|hub.UpdateEvaluationPendingHeartbeat) != 0
				log.WarnContext(ctx, "agent_update_evaluation_failed",
					slog.Bool("heartbeat_requested", heartbeatRequested), slog.Any("error", err))
			}
		}
	}
}

// evaluateUpdate sends an update command when the combination of target and
// recovery mark differs from the last decision sent on the channel. A pin
// or recovery targeting the running version can clear a queued update, so
// the server sends it even when the agent already runs that version.
// The evaluation also withdraws queued updates under HOLD or when
// FOLLOW_DEFAULT has no eligible target and the device may hold a prior
// offer. A recorded offer survives a channel reconnect. A heartbeat can
// also reveal work from before the control plane began recording offers.
//
// Mixed versions: an agent that predates the withdrawal command answers it
// with UNIMPLEMENTED. The server only logs that result (agent_command_result)
// and does not retry or negotiate; such an agent keeps its queued update.
//
// The whole decision, from reading the policy to queueing the command, runs
// under the per-channel update lock.
func (s *Service) evaluateUpdate(ctx context.Context, conn *hub.Conn, reasons hub.UpdateEvaluationReason) error {
	unlock, err := conn.LockUpdates(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if s.Hub.Get(conn.DeviceID) != conn {
		return nil
	}
	reconciled := conn.Reconciled()
	if reasons&hub.UpdateEvaluationRequired != 0 {
		conn.SetValue(initialUpdateEvaluatedKey{}, nil)
	} else if conn.Value(initialUpdateEvaluatedKey{}) != nil &&
		(reasons&hub.UpdateEvaluationPendingHeartbeat == 0 || conn.Value(releaseKey{}) != nil) {
		return nil
	}
	if err := s.applyUpdateDecision(ctx, conn); err != nil {
		return err
	}
	if reconciled {
		conn.SetValue(initialUpdateEvaluatedKey{}, true)
	}
	return nil
}

func (s *Service) applyUpdateDecision(ctx context.Context, conn *hub.Conn) error {
	pool := s.DB.AgentUpdatePool()
	d, err := s.updateTarget(ctx, pool, conn.DeviceID)
	if errors.Is(err, errDeviceRemoved) {
		return nil
	}
	if err != nil {
		return err
	}
	lastDecision := conn.Value(releaseKey{})
	if d.withdrawal != ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_UNSPECIFIED {
		if lastDecision == d.withdrawal {
			return nil
		}
		_, err = s.sendCommand(ctx, conn, commandInfo{kind: cmdWithdrawUpdate, orgID: conn.OrganizationID, updateOfferID: d.offerID},
			&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_WithdrawAgentUpdate{WithdrawAgentUpdate: &ownsandv1.WithdrawAgentUpdateCommand{}}})
		if err == nil {
			conn.SetValue(releaseKey{}, d.withdrawal)
		}
		return err
	}
	var running string
	err = pool.QueryRow(ctx, "SELECT agent_version FROM devices WHERE device_id = $1 AND state <> $2",
		conn.DeviceID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED)).Scan(&running)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// Include the recovery mark so an ordinary command for the same
	// target does not suppress revocation recovery.
	sent := fmt.Sprintf("%s/%t", d.target, d.recovery)
	if d.target == "" || (d.target == running && !d.pinned && !d.recovery) || lastDecision == sent {
		// A completed decision can end the HOLD period even without a
		// target. The next HOLD then sends its own withdrawal.
		if lastDecision == holdWithdrawKey {
			conn.SetValue(releaseKey{}, nil)
		}
		return nil
	}
	// Persist the offer before sending it. The agent can receive the
	// command and reconnect before sending any heartbeat about the update.
	offerID := newID()
	tag, err := pool.Exec(ctx, "UPDATE devices SET update_offer_id = $2 WHERE device_id = $1 AND state <> $3",
		conn.DeviceID, offerID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED))
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	_, err = s.sendCommand(ctx, conn, commandInfo{kind: cmdUpdateAgent, orgID: conn.OrganizationID},
		&ownsandv1.AgentCommand{CommandId: offerID, Command: &ownsandv1.AgentCommand_UpdateAgent{UpdateAgent: &ownsandv1.UpdateAgentCommand{TargetVersion: d.target, RevocationRecovery: d.recovery}}})
	if err == nil {
		conn.SetValue(releaseKey{}, sent)
	}
	return err
}

// versionRevoked reports whether the running version of a device is
// revoked.
func versionRevokedQuery() string {
	return "EXISTS (SELECT 1 FROM agent_releases r WHERE r.version = d.agent_version AND r.host_os = d.host_os AND r.arch = d.arch AND r.revoked)"
}
