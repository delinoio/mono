// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/uuidv7"
	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	"github.com/delinoio/mono/servers/sandflow-api/internal/engine"
)

func (s *Service) SubmitProgram(ctx context.Context, r *connect.Request[v1.SubmitProgramRequest]) (*connect.Response[v1.SubmitProgramResponse], error) {
	m := r.Msg
	if m.OrganizationId != grantFor(ctx).OrganizationID {
		return nil, rpcError(connect.CodePermissionDenied, "organization mismatch")
	}
	request, err := uuidv7.Parse(m.RequestId)
	if err != nil || request.String() != m.RequestId || len(m.InputJson) > 64<<10 || m.InputJson != "" && !json.Valid([]byte(m.InputJson)) {
		return nil, invalid("invalid request ID or JSON input")
	}
	w := &v1.Workflow{Mode: v1.Mode_MODE_TYPESCRIPT, Revision: 1, OrganizationId: m.OrganizationId, Name: m.Name, Source: m.Source, RunnerProfileId: m.GetRunnerProfileId(), Vendor: m.GetDefaultVendor()}
	if err := validateWorkflow(w); err != nil {
		return nil, err
	}
	w.WorkflowId, err = uuidv7.NewString()
	if err != nil {
		return nil, err
	}
	definition, err := proto.Marshal(w)
	if err != nil {
		return nil, err
	}
	gate := s.Billing.Allow(ctx, m.OrganizationId)
	var run *v1.Run
	var previous string
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		// The unique membership/request index serializes concurrent deliveries.
		inserted, err := tx.Exec(ctx, `INSERT INTO workflows(workflow_id,owner_id,membership_id,definition,inline_request_id)
            VALUES($1,$2,$3,$4,$5) ON CONFLICT (membership_id,owner_id,inline_request_id) WHERE inline_request_id IS NOT NULL DO NOTHING`, w.WorkflowId, owner(ctx), membership(ctx), definition, m.RequestId)
		if err != nil {
			return err
		}
		if inserted.RowsAffected() == 0 {
			var saved, original []byte
			if err := tx.QueryRow(ctx, `SELECT run_id::text,definition,fingerprint FROM workflows JOIN runs USING(workflow_id)
                WHERE owner_id=$1 AND membership_id=$2 AND inline_request_id=$3 AND request_id=$3`, owner(ctx), membership(ctx), m.RequestId).Scan(&previous, &saved, &original); err != nil {
				return err
			}
			pinned := new(v1.Workflow)
			if err := proto.Unmarshal(saved, pinned); err != nil {
				return err
			}
			w.WorkflowId = pinned.WorkflowId
			want := deliveryFingerprint("", m.InputJson)
			if !proto.Equal(w, pinned) || !bytes.Equal(original, want[:]) {
				return rpcError(connect.CodeAlreadyExists, "request ID used for a different program")
			}
			return nil
		}
		if gate != nil {
			return rpcError(connect.CodeFailedPrecondition, gate.Error())
		}
		if _, err := tx.Exec(ctx, `INSERT INTO pending_activations(membership_id,organization_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, membership(ctx), m.OrganizationId); err != nil {
			return err
		}
		run, err = start(ctx, tx, w, m.RequestId, "", m.InputJson, time.Now().UTC())
		return err
	})
	if err != nil {
		return nil, err
	}
	if previous != "" {
		run, err = s.getRun(ctx, previous)
		if err != nil {
			return nil, err
		}
	}
	return connect.NewResponse(&v1.SubmitProgramResponse{Run: run}), nil
}

func (s *Service) SendEvent(ctx context.Context, r *connect.Request[v1.SendEventRequest]) (*connect.Response[v1.SendEventResponse], error) {
	m := r.Msg
	if !validID(m.RunId) || m.StepId != nil && !validID(m.GetStepId()) || strings.TrimSpace(m.EventName) == "" || !validText(m.EventName, 256) || len(m.ValueJson) > 64<<10 || !json.Valid([]byte(m.ValueJson)) {
		return nil, invalid("invalid run, event or JSON value")
	}
	run, err := s.updateRun(ctx, m.RunId, func(run *engine.Run) error {
		return run.SendEvent(m.EventName, strings.ToLower(m.GetStepId()), json.RawMessage(m.ValueJson), time.Now().UTC())
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SendEventResponse{Run: run}), nil
}

func (s *Service) WatchRun(ctx context.Context, r *connect.Request[v1.WatchRunRequest], stream *connect.ServerStream[v1.WatchRunResponse]) error {
	id, err := uuidv7.Parse(r.Msg.RunId)
	if err != nil {
		return invalid("invalid run ID")
	}
	ctx, cancel := context.WithTimeout(ctx, 13*time.Minute)
	defer cancel()
	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	var previous []byte
	for {
		// Avoid loading large journals when the summary has not changed.
		var summary []byte
		if err := s.DB.Pool.QueryRow(ctx, `SELECT summary FROM runs JOIN workflows USING(workflow_id)
            WHERE owner_id=$1 AND membership_id=$2 AND run_id=$3`, owner(ctx), membership(ctx), id.String()).Scan(&summary); err != nil {
			return err
		}
		if !bytes.Equal(summary, previous) {
			run, err := s.getRun(ctx, id.String())
			if err != nil {
				return err
			}
			if err := stream.Send(&v1.WatchRunResponse{Event: &v1.WatchRunResponse_Run{Run: run}}); err != nil {
				return err
			}
			if run.Status == v1.Status_STATUS_CANCELLED || run.Status == v1.Status_STATUS_SUCCEEDED {
				return nil
			}
			previous = summary
		}
		select {
		case <-ctx.Done():
			return nil
		case <-poll.C:
		case <-heartbeat.C:
			org := []string{grantFor(ctx).OrganizationID}
			_, secret, _ := strings.Cut(r.Header().Get("Authorization"), " ")
			if strings.HasPrefix(secret, keyPrefix) {
				if _, err := s.authenticateKey(ctx, secret, org); err != nil {
					return err
				}
			} else {
				grant, err := s.authorize(ctx, owner(ctx), org)
				if err != nil {
					return err
				}
				if grant.MembershipID != membership(ctx) {
					return rpcError(connect.CodePermissionDenied, "membership ended")
				}
			}
			if err := stream.Send(&v1.WatchRunResponse{Event: &v1.WatchRunResponse_Keepalive{Keepalive: &v1.Keepalive{}}}); err != nil {
				return err
			}
		}
	}
}
