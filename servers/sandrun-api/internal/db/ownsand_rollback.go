// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

var (
	ErrOwnSandRemovalDrain  = errors.New("OwnSand removal claim writers did not drain")
	ErrOwnSandRemovalTokens = errors.New("OwnSand removal claims remain")
)

// IsOwnSandTeardownPaused recognizes the admission function's SQLSTATE.
func IsOwnSandTeardownPaused(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "SR001"
}

// CheckOwnSandTeardownAdmission rejects a new RPC during a rollback. The
// claim trigger checks again in the transaction that can write a token.
func (d *DB) CheckOwnSandTeardownAdmission(ctx context.Context) error {
	_, err := d.Pool.Exec(ctx, "SELECT check_ownsand_removal_admission()")
	return err
}

// OwnSandTeardownFenced reads the durable fence in the serving database.
func (d *DB) OwnSandTeardownFenced(ctx context.Context) (bool, error) {
	var fenced bool
	err := d.Pool.QueryRow(ctx, "SELECT deployment_id IS NOT NULL FROM ownsand_removal_rollback WHERE singleton").Scan(&fenced)
	return fenced, err
}

// FenceOwnSandTeardown waits for admitted claim transactions to finish. Its
// separate token query sees their commits under READ COMMITTED. A failed
// check rolls back, so it cannot leave a new fence behind.
func (d *DB) FenceOwnSandTeardown(ctx context.Context, deploymentID string) error {
	return d.inOwnSandRollbackTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '10s'"); err != nil {
			return err
		}
		fenced, err := lockOwnSandRollback(ctx, tx)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
				return ErrOwnSandRemovalDrain
			}
			return err
		}
		var tokens bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM ownsand_links WHERE removal_token IS NOT NULL)").Scan(&tokens); err != nil {
			return err
		}
		if tokens {
			return ErrOwnSandRemovalTokens
		}
		if fenced {
			return nil
		}
		_, err = tx.Exec(ctx, "UPDATE ownsand_removal_rollback SET deployment_id = $1 WHERE singleton", deploymentID)
		return err
	})
}

// The token check needs a new snapshot after the lock wait, even when the
// database role or connection settings select a different default isolation.
func (d *DB) inOwnSandRollbackTx(ctx context.Context, fn func(pgx.Tx) error) error {
	return InTxWithContexts(ctx, ctx, func(ctx context.Context) (pgx.Tx, error) {
		return d.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	}, fn)
}

func lockOwnSandRollback(ctx context.Context, tx pgx.Tx) (bool, error) {
	var fenced bool
	err := tx.QueryRow(ctx, "SELECT deployment_id IS NOT NULL FROM ownsand_removal_rollback WHERE singleton FOR UPDATE").Scan(&fenced)
	return fenced, err
}

// CancelOwnSandRollback reopens admission only if this attempt closed it.
// Lock the row first so a claim check with an unconfirmed reply finishes
// its commit or rollback before cancel tests the deployment ID.
func (d *DB) CancelOwnSandRollback(ctx context.Context, deploymentID string) error {
	return d.inOwnSandRollbackTx(ctx, func(tx pgx.Tx) error {
		fenced, err := lockOwnSandRollback(ctx, tx)
		if err != nil || !fenced {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE ownsand_removal_rollback SET deployment_id = NULL WHERE singleton AND deployment_id = $1", deploymentID)
		return err
	})
}

// ResumeOwnSandTeardown reopens admission after a confirmed deployment of
// a compatible image and retirement of the previous containers.
func (d *DB) ResumeOwnSandTeardown(ctx context.Context) error {
	_, err := d.Pool.Exec(ctx, "UPDATE ownsand_removal_rollback SET deployment_id = NULL WHERE singleton AND deployment_id IS NOT NULL")
	return err
}

// PendingCursorStarts reports whether any runner still has a Cursor program
// start that only a build with durable start reservations can recover: a saved
// exec ID (pending_program_exec_id) or a start that migration 00017 marked as
// possibly launched (legacy_cursor_start). An older worker ignores both
// columns and would launch a second program for the same claim.
//
// An ended runner without pending sandbox cleanup has no start left to
// recover. Rows that ended before SandRun cleared the marks on deletion can
// keep them until retention, so the check excludes them. An ended runner with
// pending cleanup still counts, because only a reservation-aware build keeps
// its claim bound until the sandbox ends.
func (d *DB) PendingCursorStarts(ctx context.Context) (bool, error) {
	var pending bool
	err := d.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM runners
		WHERE (pending_program_exec_id IS NOT NULL OR legacy_cursor_start)
			AND (state NOT IN ($1, $2) OR sandbox_cleanup))`,
		int16(sandrunv1.RunnerState_RUNNER_STATE_DELETED), int16(sandrunv1.RunnerState_RUNNER_STATE_FAILED)).Scan(&pending)
	return pending, err
}

// PendingGitHubSurplusClaims reports whether any GitHub surplus check still
// retains a runner removal claim (migration 00016). A worker without claim
// support counts the idle runner as capacity and deletes the whole check, so
// the claim is lost when GitHub already removed that runner.
func (d *DB) PendingGitHubSurplusClaims(ctx context.Context) (bool, error) {
	var pending bool
	err := d.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM github_surplus_checks WHERE claimed_runner_id IS NOT NULL)").Scan(&pending)
	return pending, err
}

// PendingRenewalRecoveries reports whether any pending agent claim is a vendor
// renewal that the process may not have settled (migration 00022 added
// pending_agent_claims.renewal). Only a build with durable renewal recovery
// settles such a marker after a restart or a lease handoff. An older worker
// reconciles only its in-memory admission map, so it would take over with a
// marker that it cannot settle, and organization teardown stays blocked on it.
func (d *DB) PendingRenewalRecoveries(ctx context.Context) (bool, error) {
	var pending bool
	err := d.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pending_agent_claims WHERE renewal)").Scan(&pending)
	return pending, err
}
