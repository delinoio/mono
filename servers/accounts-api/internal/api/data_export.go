// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
)

const (
	dataExportRateLimit     = 3
	dataExportRateWindow    = 24 * time.Hour
	dataExportDeliveryLease = 30 * time.Second
)

func (h *AccountHandler) RequestDataExport(ctx context.Context, _ *connect.Request[accountsv1.RequestDataExportRequest]) (*connect.Response[accountsv1.RequestDataExportResponse], error) {
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	if h.directory == nil || h.email == nil {
		return nil, unavailable("data export is not available right now")
	}

	// Persist the export request and its delivery identity before contacting
	// the email provider. Claim an existing idle pending export for the same
	// address to reuse its idempotency key, payload and daily rate limit slot.
	// A per-attempt lease and fencing token serialize
	// delivery attempts so a rejected attempt cannot terminally fail an export
	// that another attempt can still deliver.
	var exportID, recipientEmail, payload string
	var exportTime time.Time
	reused := false
	attemptToken, err := newID()
	if err != nil {
		return nil, h.internal(ctx, "request_data_export.attempt_token", err)
	}

	tx, err := h.db.Pool.Begin(ctx)
	if err != nil {
		return nil, h.internal(ctx, "request_data_export.begin", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	deleting, err := lockAndCheckAccountNotDeleting(ctx, tx, userID)
	if err != nil {
		return nil, h.internal(ctx, "request_data_export.delete_lock", err)
	}
	if deleting {
		return nil, failedPrecondition("cannot export account data after account deletion has started")
	}

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('account_export:' || $1, 0))`, userID); err != nil {
		return nil, h.internal(ctx, "request_data_export.lock", err)
	}

	now := h.timestamp()
	var existingLease *time.Time
	err = tx.QueryRow(ctx, `SELECT export_id::text, recipient_email, payload, create_time, lease_until
		FROM account_data_exports
		WHERE user_id = $1 AND status = 'pending' AND create_time > $2
		ORDER BY create_time DESC, export_id DESC
		LIMIT 1
		FOR UPDATE`, userID, now.Add(-dataExportRateWindow)).
		Scan(&exportID, &recipientEmail, &payload, &exportTime, &existingLease)
	hasPending := err == nil
	if !hasPending && !errors.Is(err, pgx.ErrNoRows) {
		return nil, h.internal(ctx, "request_data_export.load_pending", err)
	}
	if existingLease != nil && existingLease.After(h.timestamp()) {
		return nil, unavailable("a data export is already in progress; try again in a moment")
	}

	// The primary address can change while the request waits for a lock.
	// Resolve it after the export is locked, before choosing a recipient.
	dirUser, err := h.dataExportUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	now = h.timestamp()
	leaseUntil := now.Add(dataExportDeliveryLease)
	if hasPending && exportTime.After(now.Add(-dataExportRateWindow)) {
		if emailKey(recipientEmail) != emailKey(dirUser.PrimaryEmail) {
			if _, err := tx.Exec(ctx, `UPDATE account_data_exports
				SET status = 'failed', superseded = true, recipient_email = '', payload = '', lease_until = NULL, attempt_token = NULL
				WHERE export_id = $1 AND status = 'pending'`, exportID); err != nil {
				return nil, h.internal(ctx, "request_data_export.supersede_pending", err)
			}
		} else {
			if _, err := tx.Exec(ctx, `UPDATE account_data_exports
				SET lease_until = $2, attempt_token = $3, attempt_count = attempt_count + 1
				WHERE export_id = $1 AND status = 'pending'`,
				exportID, leaseUntil, attemptToken); err != nil {
				return nil, h.internal(ctx, "request_data_export.claim_pending", err)
			}
			reused = true
		}
	}

	if !reused {
		var recentCount int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM account_data_exports
			WHERE user_id = $1 AND (status IN ('pending', 'completed') OR superseded) AND create_time > $2`,
			userID, now.Add(-dataExportRateWindow)).
			Scan(&recentCount); err != nil {
			return nil, h.internal(ctx, "request_data_export.rate", err)
		}
		if recentCount >= dataExportRateLimit {
			// A superseded send may have reached the old mailbox. Keep its
			// rate limit slot and commit the scrubbing even at capacity.
			if err := tx.Commit(ctx); err != nil {
				return nil, h.internal(ctx, "request_data_export.commit_rate_limited", err)
			}
			return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("too many data export requests; try again later"))
		}

		payload, err = h.buildDataExportPayload(ctx, tx, userID, dirUser, now)
		if err != nil {
			return nil, h.internal(ctx, "request_data_export.payload", err)
		}
		exportID, err = newID()
		if err != nil {
			return nil, h.internal(ctx, "request_data_export.id", err)
		}
		recipientEmail = dirUser.PrimaryEmail
		exportTime = now

		if _, err := tx.Exec(ctx, `INSERT INTO account_data_exports
			(export_id, user_id, status, recipient_email, payload, lease_until, attempt_token, attempt_count, create_time)
			VALUES ($1, $2, 'pending', $3, $4, $5, $6, 1, $7)`,
			exportID, userID, recipientEmail, payload, leaseUntil, attemptToken, exportTime); err != nil {
			return nil, h.internal(ctx, "request_data_export.insert", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, h.internal(ctx, "request_data_export.commit_pending", err)
	}

	msg, err := email.AccountDataExportMessage(email.AccountDataExport{
		ExportID:   exportID,
		To:         recipientEmail,
		CreateTime: exportTime,
		Payload:    payload,
	})
	if err != nil {
		h.releaseOrFailDataExport(ctx, exportID, attemptToken, !reused)
		return nil, h.internal(ctx, "request_data_export.email_render", err)
	}

	// The primary address can change while the transaction commits. Verify
	// the committed recipient immediately before contacting the provider.
	if err := h.verifyDataExportRecipient(ctx, userID, recipientEmail); err != nil {
		h.releaseOrFailDataExport(ctx, exportID, attemptToken, !reused)
		return nil, err
	}
	sendErr := h.email.Send(ctx, msg)
	if errors.Is(sendErr, email.ErrAcceptanceUnknown) && ctx.Err() == nil {
		// The first send can take long enough for the primary address to
		// change. Replay the exact message only if the recipient still matches.
		if h.verifyDataExportRecipient(ctx, userID, recipientEmail) == nil {
			replayErr := h.email.Send(ctx, msg)
			// A rejected replay cannot rule out acceptance of the first send.
			if replayErr == nil || errors.Is(replayErr, email.ErrIdempotencyPayloadConflict) {
				sendErr = replayErr
			}
		}
	}

	if sendErr != nil && !errors.Is(sendErr, email.ErrIdempotencyPayloadConflict) {
		h.logger.WarnContext(ctx, "account_data_export_email_failed",
			slog.String("user_id", userID),
			slog.String("export_id", exportID),
			slog.Bool("reused", reused),
			slog.Bool("acceptance_unknown", errors.Is(sendErr, email.ErrAcceptanceUnknown)),
			slog.Any("error", sendErr))
		// Mark failed only when the provider explicitly rejected a brand-new
		// export attempt that still owns its fencing token. Otherwise release
		// the lease and keep the row pending for retry.
		markFailed := !reused && !errors.Is(sendErr, email.ErrAcceptanceUnknown)
		h.releaseOrFailDataExport(ctx, exportID, attemptToken, markFailed)
		return nil, unavailable("could not send the data export email; try again in a moment")
	}

	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	completed, err := h.completeDataExport(settleCtx, userID, exportID, exportTime)
	if err != nil {
		return nil, h.internal(ctx, "request_data_export.complete", err)
	}
	if !completed {
		return nil, unavailable("the data export is no longer active")
	}
	h.logger.InfoContext(ctx, "account_data_export_requested",
		slog.String("user_id", userID),
		slog.String("export_id", exportID))

	return connect.NewResponse(&accountsv1.RequestDataExportResponse{
		Export: &accountsv1.AccountDataExport{
			ExportId:   exportID,
			Status:     accountsv1.AccountDataExportStatus_ACCOUNT_DATA_EXPORT_STATUS_COMPLETED,
			CreateTime: timestamppb.New(exportTime),
		},
	}), nil
}

func (h *AccountHandler) dataExportUser(ctx context.Context, userID string) (directory.User, error) {
	user, err := h.directory.User(ctx, userID)
	if errors.Is(err, directory.ErrUserNotFound) || (err == nil && strings.TrimSpace(user.PrimaryEmail) == "") {
		return directory.User{}, failedPrecondition("a primary email address is required to export account data")
	}
	if err != nil {
		return directory.User{}, unavailable("could not verify your email address; try again in a moment")
	}
	return user, nil
}

func (h *AccountHandler) verifyDataExportRecipient(ctx context.Context, userID, recipientEmail string) error {
	user, err := h.dataExportUser(ctx, userID)
	if err != nil {
		return err
	}
	if emailKey(user.PrimaryEmail) != emailKey(recipientEmail) {
		return unavailable("your primary email address changed during the export request")
	}
	return ctx.Err()
}

func (h *AccountHandler) releaseOrFailDataExport(ctx context.Context, exportID, attemptToken string, markFailed bool) {
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if markFailed {
		_, _ = h.db.Pool.Exec(settleCtx, `UPDATE account_data_exports
			SET status = 'failed', recipient_email = '', payload = '', lease_until = NULL, attempt_token = NULL
			WHERE export_id = $1 AND status = 'pending' AND attempt_token = $2`,
			exportID, attemptToken)
		return
	}
	_, _ = h.db.Pool.Exec(settleCtx, `UPDATE account_data_exports
		SET lease_until = NULL, attempt_token = NULL
		WHERE export_id = $1 AND status = 'pending' AND attempt_token = $2`,
		exportID, attemptToken)
}

func (h *AccountHandler) completeDataExport(ctx context.Context, userID, exportID string, exportTime time.Time) (bool, error) {
	tx, err := h.db.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	deleting, err := lockAndCheckAccountNotDeleting(ctx, tx, userID)
	if err != nil {
		return false, err
	}
	if deleting {
		return false, tx.Commit(ctx)
	}

	tag, err := tx.Exec(ctx, `UPDATE account_data_exports
		SET status = 'completed', recipient_email = '', payload = '', lease_until = NULL, attempt_token = NULL
		WHERE export_id = $1 AND status = 'pending'`, exportID)
	if err != nil {
		return false, err
	}
	completed := tag.RowsAffected() > 0
	if completed {
		if err := h.recordAccountAudit(ctx, tx, userID, "account_data_export_requested", map[string]string{
			"export_id": exportID,
		}, exportTime); err != nil {
			return false, err
		}
	} else {
		// Another attempt may already have completed the same export.
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM account_data_exports
			WHERE export_id = $1 AND status = 'completed')`, exportID).Scan(&completed); err != nil {
			return false, err
		}
	}
	return completed, tx.Commit(ctx)
}

func (h *AccountHandler) buildDataExportPayload(ctx context.Context, tx pgx.Tx, userID string, dirUser directory.User, generatedAt time.Time) (string, error) {
	type exportedProfile struct {
		UserID       string `json:"user_id"`
		DisplayName  string `json:"display_name"`
		Username     string `json:"username,omitempty"`
		PrimaryEmail string `json:"primary_email,omitempty"`
	}
	type exportedPreferences struct {
		Language                        string `json:"language"`
		TimeZone                        string `json:"time_zone"`
		Appearance                      string `json:"appearance"`
		BillingAndAccountNoticesEnabled bool   `json:"billing_and_account_notices_enabled"`
		ProductUpdatesEnabled           bool   `json:"product_updates_enabled"`
	}
	type exportedMembership struct {
		BillingAccountID string `json:"billing_account_id"`
		Name             string `json:"name"`
		Role             string `json:"role"`
		JoinTime         string `json:"join_time"`
	}
	type exportedArchive struct {
		GeneratedAt        string               `json:"generated_at"`
		Profile            exportedProfile      `json:"profile"`
		Preferences        exportedPreferences  `json:"preferences"`
		BillingMemberships []exportedMembership `json:"billing_memberships"`
	}

	prof := exportedProfile{
		UserID:       userID,
		DisplayName:  dirUser.Name,
		PrimaryEmail: dirUser.PrimaryEmail,
	}
	var dbDisplayName, dbUsername string
	if err := tx.QueryRow(ctx, `SELECT display_name, username FROM account_profiles WHERE user_id = $1`, userID).
		Scan(&dbDisplayName, &dbUsername); err == nil {
		prof.DisplayName = dbDisplayName
		prof.Username = dbUsername
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	} else if candidate, vErr := accountUsername(strings.ToLower(strings.TrimSpace(dirUser.Username))); vErr == nil && candidate != "" {
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM account_profiles WHERE lower(username) = $1 AND user_id <> $2)`,
			candidate, userID).Scan(&taken); err != nil {
			return "", err
		}
		if !taken {
			prof.Username = candidate
		}
	}

	prefs := exportedPreferences{
		Appearance:                      "system",
		BillingAndAccountNoticesEnabled: true,
		ProductUpdatesEnabled:           false,
	}
	if err := tx.QueryRow(ctx, `SELECT language, time_zone, appearance,
			billing_and_account_notices_enabled, product_updates_enabled
		FROM account_preferences WHERE user_id = $1`, userID).
		Scan(&prefs.Language, &prefs.TimeZone, &prefs.Appearance,
			&prefs.BillingAndAccountNoticesEnabled, &prefs.ProductUpdatesEnabled); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}

	rows, err := tx.Query(ctx, `SELECT ba.billing_account_id, ba.name, m.role, m.create_time
		FROM billing_account_members m
		JOIN billing_accounts ba ON ba.billing_account_id = m.billing_account_id
		WHERE m.user_id = $1 AND ba.delete_time IS NULL
		ORDER BY ba.create_time ASC, ba.billing_account_id ASC`, userID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	memberships := make([]exportedMembership, 0)
	for rows.Next() {
		var m exportedMembership
		var joined time.Time
		if err := rows.Scan(&m.BillingAccountID, &m.Name, &m.Role, &joined); err != nil {
			return "", err
		}
		m.JoinTime = joined.UTC().Format(time.RFC3339)
		memberships = append(memberships, m)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}

	data, err := json.MarshalIndent(exportedArchive{
		GeneratedAt:        generatedAt.UTC().Format(time.RFC3339),
		Profile:            prof,
		Preferences:        prefs,
		BillingMemberships: memberships,
	}, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}
