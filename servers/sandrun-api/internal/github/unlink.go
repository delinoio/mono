// SPDX-License-Identifier: FSL-1.1-ALv2

package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

// registrationMarkerTimeout bounds the transaction that records a confirmed
// registration removal, from the GitHub answer through its COMMIT.
const registrationMarkerTimeout = 10 * time.Second

// unlinkRetirement is the outcome of retireUnlinkRunners, valid also when it
// fails.
type unlinkRetirement struct {
	// retired lists the runners that moved to DELETING.
	retired []string
	// skip lists the runners whose removal GitHub refused.
	skip map[string]bool
	// released is true when a removal marker of an idle runner committed, so
	// dispatch no longer counts that runner as capacity.
	released bool
}

// retireUnlinkRunners runs while lockTx holds the installation lock. The
// lock spans all retirements and the final unlink so JIT starts and webhooks
// cannot publish new registrations or bind jobs between commits.
func (l *Layer) retireUnlinkRunners(ctx context.Context, lockTx pgx.Tx, inst *Installation) (out unlinkRetirement, _ error) {
	idle, err := l.idleRunners(ctx, lockTx, inst.OrganizationID, inst.PoolKey())
	if err != nil {
		return out, err
	}
	pending, err := l.pendingDeletingRegistrations(ctx, lockTx, inst)
	if err != nil {
		return out, err
	}
	var conn *pgx.Conn
	out.skip = map[string]bool{}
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
			return out, err
		}
		if err := l.settleDeletingRegistration(ctx, conn, inst, p.runnerID, p.githubRunnerID); err != nil {
			return out, err
		}
	}
	for _, r := range idle {
		reg, err := l.registration(ctx, lockTx, r.ID)
		if err != nil {
			return out, err
		}
		if reg == nil || reg.githubRunnerID == 0 {
			continue
		}
		if err := connect(); err != nil {
			return out, err
		}
		step, err := l.retireUnlinkRunner(ctx, conn, inst, r.ID, reg)
		out.released = out.released || step.released
		if err != nil {
			return out, err
		}
		if step.refused {
			out.skip[r.ID] = true
		}
		if step.retired {
			out.retired = append(out.retired, r.ID)
		}
	}
	return out, nil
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
// runner took a job: the runner keeps its deletion and unlink continues. This
// path does not confirm the refusal with the busy flag of the runner, because
// the contract keeps the behavior for runners already in DELETING unchanged.
// Any other GitHub failure returns unavailable so the link and the retry stay.
func (l *Layer) settleDeletingRegistration(ctx context.Context, conn *pgx.Conn, inst *Installation, runnerID string, githubRunnerID int64) error {
	_, _, err := l.commitUnlinkRemoval(ctx, conn, inst, runnerID, false, func(tx pgx.Tx) (*registration, error) {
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
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if current.githubInstallationID != inst.GitHubID {
			return nil, nil
		}
		return &current, nil
	})
	return err
}

// commitUnlinkRemoval removes one registration in one transaction on conn.
// lock locks the runner and returns its registration, or nil when there is
// nothing to remove. It reports whether GitHub refused the removal and whether
// a removal marker committed. With confirmBusy, a refusal counts only when the
// busy flag of the runner confirms it took a job; any other 422 fails the
// removal with unavailable, like any other GitHub failure.
//
// lock and the GitHub DELETE run under ctx, so a refused or unconfirmed DELETE
// keeps the caller's cancellation and records no marker. After GitHub accepted
// the DELETE, the marker write and the COMMIT ignore the end of ctx and run
// under registrationMarkerTimeout: the registration is gone, so a lost marker
// would keep the runner counted as capacity until another unlink.
func (l *Layer) commitUnlinkRemoval(ctx context.Context, conn *pgx.Conn, inst *Installation, runnerID string, confirmBusy bool, lock func(pgx.Tx) (*registration, error)) (refused, committed bool, err error) {
	endCtx, cancel := ctx, context.CancelFunc(func() {})
	defer func() { cancel() }()
	confirmed := false
	err = db.InTxEndingUnder(ctx, func() context.Context { return endCtx }, conn.Begin, func(tx pgx.Tx) error {
		reg, err := lock(tx)
		if err != nil || reg == nil || reg.removed {
			return err
		}
		refused, err = l.deleteRegistration(ctx, inst, runnerID, reg, registrationRemovalTimeout, confirmBusy)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return api.ErrUnavailable("GitHub runner registration could not be removed; try again")
		}
		if refused {
			return nil
		}
		confirmed = true
		endCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), registrationMarkerTimeout)
		// A marker write failure is a database error: the caller applies the
		// standard database error classification.
		return l.markRegistrationRemoved(endCtx, tx, inst, runnerID, reg)
	})
	if confirmed && err != nil {
		l.svc.Logger.WarnContext(ctx, "github_runner_removal_record_failed", slog.String("organization_id", inst.OrganizationID),
			slog.String("runner_id", runnerID), slog.Any("error", err))
		// The expiry of registrationMarkerTimeout is a database failure, not
		// the deadline of a caller that is still waiting.
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("record GitHub runner removal: %v", err)
		}
	}
	return refused, confirmed && err == nil, err
}

// unlinkStep is the outcome of retireUnlinkRunner, valid also when it fails.
type unlinkStep struct {
	retired, refused, released bool
}

// retireUnlinkRunner retires one idle runner in two commits on conn. The first
// commits the removal marker right after GitHub accepted the registration
// DELETE, even when ctx ends, so dispatch stops counting the runner as capacity
// even if the second commit fails. The second moves the runner to DELETING.
func (l *Layer) retireUnlinkRunner(ctx context.Context, conn *pgx.Conn, inst *Installation, runnerID string, expected *registration) (out unlinkStep, err error) {
	found := false
	out.refused, out.released, err = l.commitUnlinkRemoval(ctx, conn, inst, runnerID, true, func(tx pgx.Tx) (*registration, error) {
		current, ok, err := lockUnlinkRunner(ctx, tx, inst, runnerID, expected)
		if err != nil || !ok {
			return nil, err
		}
		found = true
		return current, nil
	})
	if err != nil || !found || out.refused {
		return out, err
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
		out.retired = r != nil
		return err
	})
	out.retired = err == nil && out.retired
	return out, err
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
