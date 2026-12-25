// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/scheduler"
)

// This file reserves the vCPUs and memory of a paused sandbox without a VM for
// its resume. The owning contract is the Memory-state pause section of
// docs/servers-ownsand-api-foundation.md.
//
// The reservation is sandboxes.resume_reservation_command_id: while it is set,
// the allocation queries count the vCPUs and memory of the PAUSED sandbox. It
// ends with the first of these events:
//
//   - a newer revision of the sandbox (applySandboxEntry), normally RUNNING;
//   - the result of the command (settleResumeReservation), also a late one;
//   - the end of the sandbox (endSandboxTx);
//   - a command that was never queued (releaseResumeReservation).
//
// A lost result leaves the reservation in place, because the agent can still
// restore the sandbox. The next state report of the device then fences the
// command, and the answer of the fence settles the reservation.

// errResumeReservationNotReleased closes a channel whose unsent resume could not
// release its reservation, so that the state report of the replacement channel
// fences it.
var errResumeReservationNotReleased = errors.New("the reservation of an unsent resume could not be released")

// withResumeReservation reserves the vCPUs and memory of a paused sandbox
// without a VM under commandID and then queues the resume command. queue returns
// an error only when the command was not queued; the reservation is then
// released. A sandbox that has a VM needs no reservation. Without free capacity
// it fails with unavailable and changes nothing.
func (s *Service) withResumeReservation(ctx context.Context, conn *hub.Conn, orgID, sandboxID, commandID string, queue func() error) error {
	attempted, previous, err := s.reserveResume(ctx, conn.DeviceID, orgID, sandboxID, commandID)
	if err == nil {
		err = queue()
	}
	if err != nil && attempted {
		s.releaseResumeReservation(ctx, conn, sandboxID, commandID, previous)
	}
	return err
}

// reserveResume runs the reservation transaction. attempted is true when the
// reservation was written, also when the outcome of its commit is unknown.
// previous is the command that held the reservation before: a second resume
// takes it over, because the agent runs the commands of a sandbox in order.
//
// The locks follow the order of placement: the organization, the device, the
// sandbox. The device lock serializes the check with creates and with other
// resumes on the device.
func (s *Service) reserveResume(ctx context.Context, deviceID, orgID, sandboxID, commandID string) (attempted bool, previous string, err error) {
	shortage := ""
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		attempted, previous, shortage = false, "", ""
		if _, err := tx.Exec(ctx, "SELECT 1 FROM organizations WHERE organization_id = $1 FOR KEY SHARE", orgID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", deviceID); err != nil {
			return err
		}
		var vcpus int32
		var memoryMiB int64
		err := tx.QueryRow(ctx, `SELECT vcpu_count, memory_mib, COALESCE(resume_reservation_command_id::text, '') FROM sandboxes
			WHERE organization_id = $1 AND sandbox_id = $2 AND device_id = $3 AND agent_state = $4 AND memory_state_saved AND NOT delete_pending
			FOR UPDATE`, orgID, sandboxID, deviceID, int16(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)).Scan(&vcpus, &memoryMiB, &previous)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if previous == "" {
			device, err := s.loadDevice(ctx, tx, orgID, deviceID)
			if err != nil {
				return err
			}
			if shortage = scheduler.ComputeShortage(device.GetLimits(), device.GetAllocation(), vcpus, scheduler.EffectiveMemoryMiB(device.GetHostOs(), memoryMiB)); shortage != "" {
				return nil
			}
		}
		attempted = true
		_, err = tx.Exec(ctx, "UPDATE sandboxes SET resume_reservation_command_id = $2 WHERE sandbox_id = $1", sandboxID, commandID)
		return err
	})
	if err != nil {
		return attempted, previous, s.internal(ctx, "reserve the resources of the resume", err)
	}
	if shortage != "" {
		s.Logger.InfoContext(ctx, "sandbox_resume_no_capacity", slog.String("device_id", deviceID), slog.String("sandbox_id", sandboxID), slog.String("reason", shortage))
		return false, "", errUnavailable("the device has no free capacity to resume the sandbox: " + shortage)
	}
	return attempted, previous, nil
}

// releaseResumeReservation ends the reservation of a resume that never reached
// the agent and restores the reservation that it took over. The write matches
// the exact command ID. It does not depend on ctx, whose end is a common cause
// of the failure, and it retries transient database errors. When it fails, the
// channel closes, and the state report of the replacement fences the command.
func (s *Service) releaseResumeReservation(ctx context.Context, conn *hub.Conn, sandboxID, commandID, previous string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.createFailTimeout())
	defer cancel()
	attrs := []any{slog.String("device_id", conn.DeviceID), slog.String("sandbox_id", sandboxID), slog.String("command_id", commandID)}
	attempts, err := s.retryTransientDB(ctx, "resume_reservation_release_retry", attrs, func(ctx context.Context) error {
		_, err := s.DB.Pool.Exec(ctx, `UPDATE sandboxes SET resume_reservation_command_id = NULLIF($3, '')::uuid
			WHERE sandbox_id = $1 AND resume_reservation_command_id = $2`, sandboxID, commandID, previous)
		return err
	})
	if err != nil {
		closed := s.Hub.CloseIfCurrent(conn, errResumeReservationNotReleased)
		s.Logger.ErrorContext(ctx, "resume_reservation_release_failed", append(attrs, slog.Int("attempts", attempts), slog.Bool("channel_closed", closed), slog.Any("error", err))...)
	}
}

// settleResumeReservation ends the reservation of a resume whose result or fence
// answer arrived. It applies the sandbox entry in the same transaction, so a
// resumed sandbox never leaves the allocation in between.
func (s *Service) settleResumeReservation(ctx context.Context, conn *hub.Conn, commandID string, entry *ownsandv1.SandboxStateEntry, settlement *commandSettlement) error {
	if !uuidv7.Valid(commandID) {
		return nil
	}
	var sandboxID string
	var applied entryResult
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		sandboxID, applied = "", entryResult{}
		err := tx.QueryRow(ctx, `SELECT sandbox_id::text FROM sandboxes
			WHERE resume_reservation_command_id = $1 AND device_id = $2 FOR UPDATE`, commandID, conn.DeviceID).Scan(&sandboxID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if canonicalUUID(entry.GetSandboxId()) == sandboxID {
			if applied, err = s.applySandboxEntry(ctx, tx, conn.DeviceID, entry, sandboxEntryFromCommandResult); err != nil {
				return err
			}
			settlement.matched = settlement.matched || applied.known
		}
		_, err = tx.Exec(ctx, `UPDATE sandboxes SET resume_reservation_command_id = NULL
			WHERE sandbox_id = $1 AND resume_reservation_command_id = $2`, sandboxID, commandID)
		return err
	})
	if sandboxID != "" {
		settlement.record(sandboxID, applied)
	}
	return err
}

// resumeFence is a resume command whose reservation has no outcome yet.
type resumeFence struct{ sandboxID, commandID string }

// unsettledResumesTx lists the reservations that remain after a full state
// report was applied. The report runs before the server can send a resume on the
// new channel, so every listed command went to an earlier channel or was never
// sent.
func unsettledResumesTx(ctx context.Context, tx pgx.Tx, deviceID string) ([]resumeFence, error) {
	rows, err := tx.Query(ctx, `SELECT sandbox_id::text, resume_reservation_command_id::text FROM sandboxes
		WHERE device_id = $1 AND resume_reservation_command_id IS NOT NULL ORDER BY sandbox_id`, deviceID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (resumeFence, error) {
		var f resumeFence
		return f, row.Scan(&f.sandboxID, &f.commandID)
	})
}

// sendResumeFence asks the agent to confirm that a resume can no longer change
// the sandbox. The agent waits for a resume that still runs. When it gives up,
// the reservation stays until the result of the resume arrives.
func (s *Service) sendResumeFence(ctx context.Context, conn *hub.Conn, f resumeFence) {
	if _, err := s.sendCommand(ctx, conn, commandInfo{kind: cmdFenceResume, orgID: conn.OrganizationID, sandboxID: f.sandboxID},
		&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_FenceResume{FenceResume: &ownsandv1.FenceResumeCommand{
			SandboxId: f.sandboxID, ResumeCommandId: f.commandID,
		}}}); err != nil {
		s.Logger.WarnContext(ctx, "resume_fence_not_sent", slog.String("device_id", conn.DeviceID), slog.String("sandbox_id", f.sandboxID),
			slog.String("command_id", f.commandID), slog.Any("error", err))
	}
}
