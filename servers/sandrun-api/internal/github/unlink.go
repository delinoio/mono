// SPDX-License-Identifier: FSL-1.1-ALv2

package github

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

// retireUnlinkRunners runs while lockTx holds the installation lock. The
// lock spans all retirements and the final unlink so JIT starts and webhooks
// cannot publish new registrations or bind jobs between commits.
func (l *Layer) retireUnlinkRunners(ctx context.Context, lockTx pgx.Tx, inst *Installation) ([]string, map[string]bool, error) {
	idle, err := l.idleRunners(ctx, lockTx, inst.OrganizationID, inst.PoolKey())
	if err != nil {
		return nil, nil, err
	}
	pending, err := l.pendingDeletingRegistrations(ctx, lockTx, inst)
	if err != nil {
		return nil, nil, err
	}
	var conn *pgx.Conn
	var retired []string
	skip := map[string]bool{}
	connect := func() error {
		if conn != nil {
			return nil
		}
		// Use a separate connection so each retirement can commit without
		// releasing the installation lock. The pool can be full of
		// transactions waiting for that lock. A transaction pooler can be
		// full of them too, so connect to the session endpoint.
		var err error
		conn, err = l.svc.DB.ConnectSession(ctx)
		return err
	}
	defer func() {
		if conn != nil {
			conn.Close(ctx)
		}
	}()
	// A DELETING runner whose registration removal is still pending would
	// lose its retry once the link is gone: cleanup then finds no installation
	// and deletes the sandbox. Settle those registrations first and fail the
	// unlink while GitHub cannot confirm them.
	for _, p := range pending {
		if err := connect(); err != nil {
			return retired, nil, err
		}
		if err := l.settleDeletingRegistration(ctx, conn, inst, p.runnerID, p.githubRunnerID); err != nil {
			return retired, nil, err
		}
	}
	for _, r := range idle {
		reg, err := l.registration(ctx, lockTx, r.ID)
		if err != nil {
			return retired, nil, err
		}
		if reg == nil || reg.githubRunnerID == 0 {
			continue
		}
		if err := connect(); err != nil {
			return retired, nil, err
		}
		committed, refused, err := l.retireUnlinkRunner(ctx, conn, inst, r.ID, reg)
		if err != nil {
			return retired, nil, err
		}
		if refused {
			skip[r.ID] = true
		}
		if committed {
			retired = append(retired, r.ID)
		}
	}
	return retired, skip, nil
}

// pendingRegistration is a known GitHub registration of a DELETING runner
// whose removal is not yet recorded.
type pendingRegistration struct {
	runnerID       string
	githubRunnerID int64
}

// pendingDeletingRegistrations lists unbound DELETING runners of the pool whose
// known registration has no removal marker.
func (l *Layer) pendingDeletingRegistrations(ctx context.Context, q db.Querier, inst *Installation) ([]pendingRegistration, error) {
	rows, err := q.Query(ctx, `
		SELECT r.runner_id::text, g.github_runner_id
		FROM runners r JOIN github_runners g USING (runner_id)
		WHERE r.organization_id = $1 AND r.kind = $2 AND r.pool_key = $3 AND r.request_id IS NULL AND r.state = $4
		  AND g.github_runner_id IS NOT NULL AND NOT g.registration_removed AND g.github_installation_id = $5
		ORDER BY r.runner_id`, inst.OrganizationID, int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB), inst.PoolKey(),
		int16(sandrunv1.RunnerState_RUNNER_STATE_DELETING), inst.GitHubID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (pendingRegistration, error) {
		var p pendingRegistration
		err := row.Scan(&p.runnerID, &p.githubRunnerID)
		return p, err
	})
}

// settleDeletingRegistration removes the pending registration of a DELETING
// runner and commits its removal marker on conn. A GitHub refusal means the
// runner took a job: the runner keeps its deletion and unlink continues. Any
// other GitHub failure returns unavailable so the link and the retry stay.
func (l *Layer) settleDeletingRegistration(ctx context.Context, conn *pgx.Conn, inst *Installation, runnerID string, githubRunnerID int64) error {
	return db.InTxWithContexts(ctx, ctx, conn.Begin, func(tx pgx.Tx) error {
		var current registration
		err := tx.QueryRow(ctx, `
			SELECT g.github_installation_id, g.github_runner_id, g.registration_removed
			FROM runners r JOIN github_runners g USING (runner_id)
			WHERE r.runner_id = $1 AND r.organization_id = $2 AND r.request_id IS NULL AND r.state = $3
			  AND g.github_runner_id = $4
			FOR UPDATE OF r, g`, runnerID, inst.OrganizationID, int16(sandrunv1.RunnerState_RUNNER_STATE_DELETING), githubRunnerID).
			Scan(&current.githubInstallationID, &current.githubRunnerID, &current.removed)
		if errors.Is(err, pgx.ErrNoRows) {
			// The runner finished deletion or changed its registration.
			return nil
		}
		if err != nil {
			return err
		}
		if current.removed || current.githubInstallationID != inst.GitHubID {
			return nil
		}
		if _, err := l.removeKnownRegistration(ctx, tx, inst, runnerID, &current); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if pe := new(providerRemovalError); errors.As(err, &pe) {
				return api.ErrUnavailable("GitHub runner registration could not be removed; try again")
			}
			return err
		}
		return nil
	})
}

// retireUnlinkRunner retires one idle runner in two commits on conn. The first
// commits the removal marker right after GitHub accepted the registration
// DELETE, so dispatch stops counting the runner as capacity even if the second
// commit fails. The second moves the runner to DELETING.
func (l *Layer) retireUnlinkRunner(ctx context.Context, conn *pgx.Conn, inst *Installation, runnerID string, expected *registration) (retired, refused bool, err error) {
	found := false
	err = db.InTxWithContexts(ctx, ctx, conn.Begin, func(tx pgx.Tx) error {
		current, ok, err := lockUnlinkRunner(ctx, tx, inst, runnerID, expected)
		if err != nil || !ok {
			return err
		}
		found = true
		if current.removed {
			return nil
		}
		refused, err = l.removeKnownRegistration(ctx, tx, inst, runnerID, current)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if pe := new(providerRemovalError); errors.As(err, &pe) {
				return api.ErrUnavailable("GitHub runner registration could not be removed; try again")
			}
			// A marker write failure is a database error: the caller applies
			// the standard database error classification.
			return err
		}
		return nil
	})
	if err != nil || !found || refused {
		return false, refused, err
	}
	err = db.InTxWithContexts(ctx, ctx, conn.Begin, func(tx pgx.Tx) error {
		_, ok, err := lockUnlinkRunner(ctx, tx, inst, runnerID, expected)
		if err != nil || !ok {
			return err
		}
		r, err := l.engine.DeleteIdleRunnerTx(ctx, tx, inst.OrganizationID, runnerID, sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP)
		if err == nil && r == nil {
			return errors.New("idle GitHub runner changed during unlink retirement")
		}
		retired = r != nil
		return err
	})
	return err == nil && retired, false, err
}

// lockUnlinkRunner locks an idle runner and its registration and reports
// false when the runner is no longer idle or has no registration.
func lockUnlinkRunner(ctx context.Context, tx pgx.Tx, inst *Installation, runnerID string, expected *registration) (*registration, bool, error) {
	var current registration
	err := tx.QueryRow(ctx, `
		SELECT g.github_installation_id, g.github_runner_id, g.registration_removed
		FROM runners r JOIN github_runners g USING (runner_id)
		WHERE r.runner_id = $1 AND r.organization_id = $2 AND r.request_id IS NULL AND r.state = ANY($3)
		  AND g.github_runner_id IS NOT NULL
		FOR UPDATE OF r, g`, runnerID, inst.OrganizationID, idleRunnerStates).
		Scan(&current.githubInstallationID, &current.githubRunnerID, &current.removed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if current.githubInstallationID != inst.GitHubID || current.githubRunnerID != expected.githubRunnerID {
		return nil, false, errors.New("GitHub runner registration changed during unlink")
	}
	return &current, true, nil
}
