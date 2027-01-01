// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/go/uuidv7"
	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/sandflow-api/internal/engine"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
)

// Pins both the workflow program and the identity of its execution resources.
// The owner is always read from the parent workflow.
type execution struct {
	Run                             *engine.Run
	OrganizationID, RunnerProfileID string
	Vendor                          v1.Vendor
	MemoryRevision                  uint32
}

var statuses = map[engine.Status]v1.Status{
	engine.StatusRunning:   v1.Status_STATUS_RUNNING,
	engine.StatusWaiting:   v1.Status_STATUS_WAITING,
	engine.StatusPaused:    v1.Status_STATUS_PAUSED,
	engine.StatusSucceeded: v1.Status_STATUS_SUCCEEDED,
	engine.StatusCancelled: v1.Status_STATUS_CANCELLED,
}
var kinds = map[engine.Kind]v1.Kind{
	engine.KindSandboxProvision: v1.Kind_KIND_SANDBOX_PROVISION,
	engine.KindSandboxExec:      v1.Kind_KIND_SANDBOX_EXEC,
	engine.KindSandboxReadFile:  v1.Kind_KIND_SANDBOX_READ_FILE,
	engine.KindSandboxWriteFile: v1.Kind_KIND_SANDBOX_WRITE_FILE,
	engine.KindSandboxSnapshot:  v1.Kind_KIND_SANDBOX_SNAPSHOT,
	engine.KindSandboxPause:     v1.Kind_KIND_SANDBOX_PAUSE,
	engine.KindSandboxResume:    v1.Kind_KIND_SANDBOX_RESUME,
	engine.KindSandboxRelease:   v1.Kind_KIND_SANDBOX_RELEASE,
	engine.KindDevicesList:      v1.Kind_KIND_DEVICES_LIST,
	engine.KindCrewSend:         v1.Kind_KIND_CREW_SEND,
	engine.KindScript:           v1.Kind_KIND_SCRIPT,
	engine.KindAgent:            v1.Kind_KIND_AGENT,
	engine.KindCommand:          v1.Kind_KIND_COMMAND,
	engine.KindManager:          v1.Kind_KIND_MANAGER,
	engine.KindSleep:            v1.Kind_KIND_SLEEP,
	engine.KindEvent:            v1.Kind_KIND_EVENT,
	engine.KindApproval:         v1.Kind_KIND_APPROVAL,
}
var actions = map[v1.Action]engine.Action{
	v1.Action_ACTION_RESOLVE: engine.ActionResolve,
	v1.Action_ACTION_RETRY:   engine.ActionRetry,
	v1.Action_ACTION_APPROVE: engine.ActionApprove,
	v1.Action_ACTION_REJECT:  engine.ActionReject,
	v1.Action_ACTION_EVENT:   engine.ActionEvent,
	v1.Action_ACTION_CANCEL:  engine.ActionCancel,
}

func (e execution) summary() *v1.Run {
	r := e.Run
	return &v1.Run{
		RunId: r.ID, WorkflowId: r.WorkflowID, OrganizationId: e.OrganizationID,
		Status: statuses[r.Status], Error: r.Error,
		CreatedAt: prototime.TimestampPtr(&r.CreatedAt), UpdatedAt: prototime.TimestampPtr(&r.UpdatedAt), WakeAt: prototime.TimestampPtr(r.WakeAt),
	}
}

func (e execution) history() *v1.Run {
	out := e.summary()
	out.OutputJson = string(e.Run.Output)
	for _, s := range e.Run.Steps {
		step := &v1.Step{
			StepId: s.ID, Name: s.Name, ParentId: s.ParentID, GroupId: s.GroupID,
			Kind: kinds[s.Kind], Status: statuses[s.Status], WakeAt: prototime.TimestampPtr(s.WakeAt),
			PayloadJson: string(s.Payload), ResultJson: string(s.Result), Error: s.Error,
		}
		for _, a := range s.Attempts {
			step.Attempts = append(step.Attempts, &v1.Attempt{
				AttemptId: a.ID, DeviceId: a.DeviceID, SessionId: a.SessionID, Manual: a.Manual,
				StartedAt: prototime.TimestampPtr(&a.StartedAt), EndedAt: prototime.TimestampPtr(a.EndedAt),
				OutputJson: string(a.Output), Error: a.Error,
			})
		}
		out.Steps = append(out.Steps, step)
	}
	return out
}

func encode(e execution) ([]byte, []byte, error) {
	state, err := json.Marshal(e)
	if err != nil {
		return nil, nil, err
	}
	brief, err := proto.Marshal(e.summary())
	return state, brief, err
}

// The caller holds the workflow lock.
func start(ctx context.Context, tx pgx.Tx, w *v1.Workflow, requestID string, event, input string, now time.Time) (*v1.Run, error) {
	fingerprint := deliveryFingerprint(event, input)
	if event != "" && event != w.EventName {
		return nil, rpcError(connect.CodeFailedPrecondition, "event does not match the workflow")
	}
	head, err := latest(ctx, tx, w.WorkflowId)
	if err != nil {
		return nil, err
	}
	id, err := uuidv7.NewString()
	if err != nil {
		return nil, err
	}
	mode := engine.ModeTypeScript
	if w.Mode == v1.Mode_MODE_GOAL {
		mode = engine.ModeGoal
	}
	def := engine.Definition{
		Mode: mode, Source: w.Source, Constraints: w.Constraints, AllowDelegation: w.AllowDelegation,
	}
	run, err := engine.NewRun(id, w.WorkflowId, def, json.RawMessage(input), head.Markdown, now)
	if err != nil {
		return nil, err
	}
	e := execution{
		Run: run, OrganizationID: w.OrganizationId, RunnerProfileID: w.RunnerProfileId,
		Vendor: w.Vendor, MemoryRevision: head.Revision,
	}
	state, brief, err := encode(e)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO runs(run_id,workflow_id,request_id,fingerprint,state,summary,due_at) VALUES($1,$2,$3,$4,$5,$6,$7)`, id, w.WorkflowId, requestID, fingerprint[:], state, brief, now)
	if err != nil {
		return nil, err
	}
	return e.history(), nil
}

func deliveryFingerprint(event, input string) [sha256.Size]byte {
	return sha256.Sum256([]byte(event + "\x00" + input))
}

func (s *Service) StartRun(ctx context.Context, r *connect.Request[v1.StartRunRequest]) (*connect.Response[v1.StartRunResponse], error) {
	m := r.Msg
	request, err := uuidv7.Parse(m.RequestId)
	if err != nil || request.String() != m.RequestId || !validText(m.EventName, 200) || len(m.InputJson) > 64<<10 || m.InputJson != "" && !json.Valid([]byte(m.InputJson)) {
		return nil, invalid("invalid request ID, event or JSON input")
	}
	var run *v1.Run
	var previous string
	// Defer the gate until after the idempotent read so retries of committed
	// deliveries work during a block. No network call holds a workflow lock.
	gate := s.Billing.Allow(ctx, grantFor(ctx).OrganizationID)
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		w, err := lockWorkflow(ctx, tx, m.WorkflowId)
		if err != nil {
			return err
		}
		// Check redelivery before applying the current workflow's trigger rules.
		var original []byte
		err = tx.QueryRow(ctx, "SELECT run_id::text,fingerprint FROM runs WHERE workflow_id=$1 AND request_id=$2", w.WorkflowId, m.RequestId).Scan(&previous, &original)
		if err == nil {
			want := deliveryFingerprint(m.EventName, m.InputJson)
			if !bytes.Equal(original, want[:]) {
				return rpcError(connect.CodeAlreadyExists, "request ID used for a different delivery")
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if gate != nil {
			return rpcError(connect.CodeFailedPrecondition, gate.Error())
		}
		run, err = start(ctx, tx, w, m.RequestId, m.EventName, m.InputJson, time.Now().UTC())
		return err
	})
	if err != nil {
		return nil, err
	}
	if previous != "" {
		// A history read can contact R2. Release the workflow lock first.
		run, err = s.getRun(ctx, previous)
		if err != nil {
			return nil, err
		}
	}
	return connect.NewResponse(&v1.StartRunResponse{Run: run}), nil
}

func (s *Service) GetRun(ctx context.Context, r *connect.Request[v1.GetRunRequest]) (*connect.Response[v1.GetRunResponse], error) {
	id, err := uuidv7.Parse(r.Msg.RunId)
	if err != nil {
		return nil, invalid("invalid run ID")
	}
	run, err := s.getRun(ctx, id.String())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.GetRunResponse{Run: run}), nil
}

func (s *Service) getRun(ctx context.Context, id string) (*v1.Run, error) {
	var state, digest []byte
	var size int
	var workflow string
	if err := s.DB.Pool.QueryRow(ctx, `SELECT state,archive_sha256,coalesce(archive_size,0),workflow_id::text
 FROM runs JOIN workflows USING(workflow_id) WHERE owner_id=$1 AND run_id=$2
 AND membership_id = $3::uuid`, owner(ctx), id, membership(ctx)).Scan(&state, &digest, &size, &workflow); err != nil {
		return nil, err
	}
	if state == nil {
		if s.Archive == nil {
			return nil, rpcError(connect.CodeUnavailable, "run archive unavailable")
		}
		data, err := s.Archive.Get(ctx, archiveKey(id, digest), size)
		sum := sha256.Sum256(data)
		if err != nil || len(data) != size || !bytes.Equal(digest, sum[:]) {
			slog.WarnContext(ctx, "sandflow_archive_read_failed", "run_id", id)
			return nil, rpcError(connect.CodeUnavailable, "run archive unavailable")
		}
		state = data
	}
	var e execution
	if err := json.Unmarshal(state, &e); err != nil {
		return nil, err
	}
	if e.Run == nil || e.Run.ID != id || e.Run.WorkflowID != workflow {
		return nil, errors.New("invalid run identity")
	}
	return e.history(), nil
}

func (s *Service) ListRuns(ctx context.Context, r *connect.Request[v1.ListRunsRequest]) (*connect.Response[v1.ListRunsResponse], error) {
	if !validID(r.Msg.WorkflowId) {
		return nil, invalid("invalid workflow ID")
	}
	cursor, err := beforeID(r.Msg.PageToken)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Pool.Query(ctx, `SELECT summary FROM runs JOIN workflows USING(workflow_id)
 WHERE owner_id=$1 AND workflow_id=$2 AND ($3::uuid IS NULL OR run_id<$3) AND membership_id = $5::uuid
 ORDER BY run_id DESC LIMIT $4`, owner(ctx), r.Msg.WorkflowId, cursor, pageSize+1, membership(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := new(v1.ListRunsResponse)
	for rows.Next() {
		if len(out.Runs) == pageSize {
			out.NextPageToken = out.Runs[pageSize-1].RunId
			break
		}
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		run := new(v1.Run)
		if err := proto.Unmarshal(raw, run); err != nil {
			return nil, err
		}
		out.Runs = append(out.Runs, run)
	}
	return connect.NewResponse(out), rows.Err()
}

func (s *Service) Intervene(ctx context.Context, r *connect.Request[v1.InterveneRequest]) (*connect.Response[v1.InterveneResponse], error) {
	m := r.Msg
	action, ok := actions[m.Action]
	if !ok || !validID(m.RunId) || len(m.ValueJson) > 64<<10 {
		return nil, invalid("invalid action, run or value")
	}
	run, err := s.updateRun(ctx, m.RunId, func(run *engine.Run) error {
		return run.Intervene(action, m.StepId, json.RawMessage(m.ValueJson), time.Now().UTC())
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.InterveneResponse{Run: run}), nil
}

func (s *Service) updateRun(ctx context.Context, runID string, apply func(*engine.Run) error) (*v1.Run, error) {
	var e execution
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		var raw []byte
		var leased bool
		err := tx.QueryRow(ctx, `SELECT state,coalesce(lease_until>clock_timestamp(),false) FROM runs JOIN workflows USING(workflow_id)
  WHERE owner_id=$1 AND run_id=$2 AND membership_id = $3::uuid FOR UPDATE OF runs`, owner(ctx), runID, membership(ctx)).Scan(&raw, &leased)
		if err != nil {
			return err
		}
		if leased {
			return rpcError(connect.CodeAborted, "an execution turn is in progress; try again")
		}
		if raw == nil {
			return rpcError(connect.CodeFailedPrecondition, "operation does not match the current step")
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		if err := apply(e.Run); err != nil {
			return rpcError(connect.CodeFailedPrecondition, "operation does not match the current step")
		}
		return save(ctx, tx, e)
	})
	if err != nil {
		return nil, err
	}
	return e.history(), nil
}

// The caller has locked this run and checked its lease or established that
// the previous lease expired.
func save(ctx context.Context, tx pgx.Tx, e execution) error {
	state, brief, err := encode(e)
	if err != nil {
		return err
	}
	var due, finishedAt *time.Time
	switch e.Run.Status {
	case engine.StatusRunning:
		now := time.Now()
		due = &now
	case engine.StatusWaiting:
		due = e.Run.WakeAt
	case engine.StatusSucceeded, engine.StatusCancelled:
		finishedAt = &e.Run.UpdatedAt
	}
	_, err = tx.Exec(ctx, `UPDATE runs SET state=$2,summary=$3,due_at=$4,finished_at=$5,lease_id=NULL,lease_until=NULL WHERE run_id=$1`, e.Run.ID, state, brief, due, finishedAt)
	return err
}
