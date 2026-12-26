// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/uuidv7"
	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	"github.com/delinoio/mono/servers/sandflow-api/internal/engine"
)

// Workers across replicas may run at the same time. A scheduler locks a
// workflow only while it advances its timer and inserts the new run.
func (s *Service) trigger(ctx context.Context) error {
	return s.DB.InTx(ctx, func(tx pgx.Tx) error {
		var raw []byte
		var now time.Time
		err := tx.QueryRow(ctx, `SELECT definition,now() FROM workflows WHERE next_trigger<=now()
    ORDER BY next_trigger LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&raw, &now)
		if err != nil {
			return err
		}
		w := new(v1.Workflow)
		if err := proto.Unmarshal(raw, w); err != nil {
			return err
		}
		if _, err := start(ctx, tx, w, nil, "", "", now.UTC()); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE workflows SET next_trigger=$2 WHERE workflow_id=$1", w.WorkflowId, after(now, w.IntervalSeconds))
		return err
	})
}

type claim struct {
	owner, lease string
	state        execution
}

func (s *Service) claim(ctx context.Context) (claim, error) {
	var c claim
	lease, err := uuidv7.NewString()
	if err != nil {
		return c, err
	}
	c.lease = lease
	var raw []byte
	err = s.DB.Pool.QueryRow(ctx, `WITH candidate AS (
  SELECT run_id FROM runs WHERE due_at<=now() AND (lease_until IS NULL OR lease_until<=now())
  ORDER BY due_at,run_id LIMIT 1 FOR UPDATE SKIP LOCKED
 )
 UPDATE runs r SET lease_id=$1,lease_until=now()+interval '1 minute'
 FROM candidate c,workflows w WHERE c.run_id=r.run_id AND w.workflow_id=r.workflow_id
 RETURNING w.owner_id,r.state`, lease).Scan(&c.owner, &raw)
	if err != nil {
		return c, err
	}
	err = json.Unmarshal(raw, &c.state)
	return c, err
}

// The caller has locked this run and checked its lease or established that
// the previous lease expired.
func save(ctx context.Context, tx pgx.Tx, e execution) error {
	state, brief, err := encode(e)
	if err != nil {
		return err
	}
	var due *time.Time
	switch e.Run.Status {
	case engine.StatusRunning:
		now := time.Now()
		due = &now
	case engine.StatusWaiting:
		due = e.Run.WakeAt
	}
	_, err = tx.Exec(ctx, `UPDATE runs SET state=$2,summary=$3,due_at=$4,lease_id=NULL,lease_until=NULL WHERE run_id=$1`, e.Run.ID, state, brief, due)
	return err
}

var errLeaseLost = errors.New("execution lease lost")

func (s *Service) commitTurn(ctx context.Context, c claim) error {
	e := c.state
	return s.DB.InTx(ctx, func(tx pgx.Tx) error {
		var valid bool
		err := tx.QueryRow(ctx, `SELECT lease_until>clock_timestamp() FROM runs WHERE run_id=$1 AND lease_id=$2 FOR UPDATE`, e.Run.ID, c.lease).Scan(&valid)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !valid {
			return errLeaseLost
		}
		if err != nil {
			return err
		}
		if e.Run.Status == engine.StatusSucceeded {
			if _, err := tx.Exec(ctx, "SELECT workflow_id FROM workflows WHERE workflow_id=$1 FOR UPDATE", e.Run.WorkflowID); err != nil {
				return err
			}
			head, err := latest(ctx, tx, e.Run.WorkflowID)
			if err != nil {
				return err
			}
			if head.Revision == e.MemoryRevision && e.Run.Memory != "" && e.Run.Memory != head.Markdown {
				if _, err := appendMemory(ctx, tx, e.Run.WorkflowID, e.Run.Memory, head.Revision); err != nil {
					return err
				}
			}
		}
		return save(ctx, tx, e)
	})
}

func (s *Service) advance(ctx context.Context) error {
	c, err := s.claim(ctx)
	if err != nil {
		return err
	}
	e := c.state
	exec := s.Executor(c.owner, &v1.Workflow{OrganizationId: e.OrganizationID, RunnerProfileId: e.RunnerProfileID, Vendor: e.Vendor})
	if err := e.Run.Advance(ctx, exec, time.Now().UTC()); err != nil {
		slog.WarnContext(ctx, "sandflow_advance_failed", "run_id", e.Run.ID)
		return err
	}
	if err := s.commitTurn(ctx, c); err != nil {
		slog.WarnContext(ctx, "sandflow_commit_failed", "run_id", e.Run.ID, "lease_lost", errors.Is(err, errLeaseLost))
		return err
	}
	slog.InfoContext(ctx, "sandflow_run_advanced", "run_id", e.Run.ID, "status", e.Run.Status)
	return nil
}

// Work runs the scheduler independently of execution so that slow remote
// calls cannot delay timers. Database leases, not process memory, own work.
func (s *Service) Work(ctx context.Context) {
	var workers sync.WaitGroup
	loop := func(name string, step func(context.Context) error) {
		workers.Go(func() {
			for ctx.Err() == nil {
				op, cancel := context.WithTimeout(ctx, 50*time.Second)
				err := step(op)
				cancel()
				if err == nil {
					continue
				}
				if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
					slog.WarnContext(ctx, "sandflow_worker_failed", "worker", name)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		})
	}
	loop("schedule", s.trigger)
	for range 4 {
		loop("run", s.advance)
	}
	workers.Wait()
}
