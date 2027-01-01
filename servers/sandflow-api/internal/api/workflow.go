// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	"github.com/delinoio/mono/servers/internal/prototime"
)

const (
	memoryLimit = 64 << 10
	pageSize    = 20
)

func beforeID(token string) (*string, error) {
	if token == "" {
		return nil, nil
	}
	if !validID(token) {
		return nil, invalid("invalid page token")
	}
	return &token, nil
}

func validateWorkflow(w *v1.Workflow) error {
	if w == nil || strings.TrimSpace(w.Name) == "" || !validText(w.Name, 200) ||
		strings.TrimSpace(w.Source) == "" || !validText(w.Source, 128<<10) ||
		!validText(w.Constraints, 16<<10) || !validText(w.EventName, 200) ||
		strings.TrimSpace(w.EventName) != w.EventName {
		return invalid("invalid workflow text")
	}
	if w.Mode != v1.Mode_MODE_TYPESCRIPT && w.Mode != v1.Mode_MODE_GOAL {
		return invalid("choose a workflow mode")
	}
	if !(w.Mode == v1.Mode_MODE_TYPESCRIPT && w.Vendor == v1.Vendor_VENDOR_UNSPECIFIED) && w.Vendor != v1.Vendor_VENDOR_CLAUDE_CODE && w.Vendor != v1.Vendor_VENDOR_OPENAI_CODEX {
		return invalid("choose an agent vendor")
	}
	if w.IntervalSeconds != 0 && (w.IntervalSeconds < 60 || w.IntervalSeconds > 365*24*3600) {
		return invalid("interval must be between one minute and one year")
	}
	if !validID(w.OrganizationId) || w.RunnerProfileId != "" && !validID(w.RunnerProfileId) {
		return invalid("invalid organization or runner profile")
	}
	if w.WorkflowId != "" && !validID(w.WorkflowId) {
		return invalid("invalid workflow ID")
	}
	return nil
}

func lockWorkflow(ctx context.Context, tx pgx.Tx, id string) (*v1.Workflow, error) {
	if !validID(id) {
		return nil, invalid("invalid workflow ID")
	}
	var raw []byte
	if err := tx.QueryRow(ctx, "SELECT definition FROM workflows WHERE inline_request_id IS NULL AND owner_id=$1 AND workflow_id=$2 AND membership_id = $3::uuid FOR UPDATE", owner(ctx), id, membership(ctx)).Scan(&raw); err != nil {
		return nil, err
	}
	w := new(v1.Workflow)
	return w, proto.Unmarshal(raw, w)
}

func (s *Service) SaveWorkflow(ctx context.Context, r *connect.Request[v1.SaveWorkflowRequest]) (*connect.Response[v1.SaveWorkflowResponse], error) {
	w := r.Msg.Workflow
	if err := validateWorkflow(w); err != nil {
		return nil, err
	}
	grant := grantFor(ctx)
	if grant.OrganizationID != w.OrganizationId {
		return nil, rpcError(connect.CodePermissionDenied, "workflow organization mismatch")
	}
	w = proto.CloneOf(w)
	// Store a canonical definition without unknown fields that the Rust worker rejects.
	w.ProtoReflect().SetUnknown(nil)
	w.LastSkippedAt, w.SkippedCount = nil, 0
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		create := w.WorkflowId == ""
		if create {
			if w.Revision != 0 {
				return invalid("new workflows start at revision zero")
			}
			id, err := uuidv7.NewString()
			if err != nil {
				return err
			}
			w.WorkflowId = id
		} else {
			current, err := lockWorkflow(ctx, tx, w.WorkflowId)
			if err != nil {
				return err
			}
			if w.Revision != current.Revision || w.Revision == ^uint32(0) {
				return rpcError(connect.CodeAborted, "workflow changed; refresh before saving")
			}
			w.WorkflowId = current.WorkflowId
		}
		w.Revision++
		data, err := proto.Marshal(w)
		if err != nil {
			return err
		}
		due := after(time.Now(), w.IntervalSeconds)
		var lastSkippedAt *time.Time
		if create {
			err = tx.QueryRow(ctx, `INSERT INTO workflows (workflow_id,owner_id,definition,next_trigger,membership_id)
 VALUES($1,$2,$3,$4,$5) RETURNING last_skipped_at,skipped_count`, w.WorkflowId, owner(ctx), data, due, membership(ctx)).Scan(&lastSkippedAt, &w.SkippedCount)
		} else {
			err = tx.QueryRow(ctx, `UPDATE workflows SET definition=$3,next_trigger=$4
 WHERE workflow_id=$1 AND owner_id=$2 RETURNING last_skipped_at,skipped_count`, w.WorkflowId, owner(ctx), data, due).Scan(&lastSkippedAt, &w.SkippedCount)
		}
		if err == nil {
			w.LastSkippedAt = prototime.TimestampPtr(lastSkippedAt)
			_, err = tx.Exec(ctx, `INSERT INTO pending_activations (membership_id,organization_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, grant.MembershipID, grant.OrganizationID)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SaveWorkflowResponse{Workflow: w}), nil
}

func (s *Service) ListWorkflows(ctx context.Context, r *connect.Request[v1.ListWorkflowsRequest]) (*connect.Response[v1.ListWorkflowsResponse], error) {
	cursor, err := beforeID(r.Msg.PageToken)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Pool.Query(ctx, `SELECT definition,last_skipped_at,skipped_count FROM workflows
 WHERE inline_request_id IS NULL AND owner_id=$1 AND ($2::uuid IS NULL OR workflow_id<$2) AND membership_id = $4::uuid
 ORDER BY workflow_id DESC LIMIT $3`, owner(ctx), cursor, pageSize+1, membership(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := new(v1.ListWorkflowsResponse)
	for rows.Next() {
		if len(out.Workflows) == pageSize {
			out.NextPageToken = out.Workflows[pageSize-1].WorkflowId
			break
		}
		var data []byte
		var lastSkippedAt *time.Time
		var skippedCount uint64
		if err := rows.Scan(&data, &lastSkippedAt, &skippedCount); err != nil {
			return nil, err
		}
		w := new(v1.Workflow)
		if err := proto.Unmarshal(data, w); err != nil {
			return nil, err
		}
		w.LastSkippedAt, w.SkippedCount = prototime.TimestampPtr(lastSkippedAt), skippedCount
		out.Workflows = append(out.Workflows, w)
	}
	return connect.NewResponse(out), rows.Err()
}

// A workflow row lock serializes memory changes, including the first revision.
func latest(ctx context.Context, tx pgx.Tx, id string) (*v1.Memory, error) {
	m := new(v1.Memory)
	err := tx.QueryRow(ctx, "SELECT revision,markdown FROM memory WHERE workflow_id=$1 ORDER BY revision DESC LIMIT 1", id).Scan(&m.Revision, &m.Markdown)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, nil
	}
	return m, err
}

func appendMemory(ctx context.Context, tx pgx.Tx, id, text string, rev uint32) (*v1.Memory, error) {
	if !validText(text, memoryLimit) || rev == ^uint32(0) {
		return nil, invalid("invalid memory document")
	}
	if text == "" {
		if _, err := tx.Exec(ctx, "DELETE FROM memory WHERE workflow_id=$1", id); err != nil {
			return nil, err
		}
	}
	var created time.Time
	if err := tx.QueryRow(ctx, "INSERT INTO memory(workflow_id,revision,markdown) VALUES($1,$2,$3) RETURNING created_at", id, rev+1, text).Scan(&created); err != nil {
		return nil, err
	}
	return &v1.Memory{Markdown: text, Revision: rev + 1, CreatedAt: timestamppb.New(created)}, nil
}

func (s *Service) SaveMemory(ctx context.Context, r *connect.Request[v1.SaveMemoryRequest]) (*connect.Response[v1.SaveMemoryResponse], error) {
	m := r.Msg
	var saved *v1.Memory
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := lockWorkflow(ctx, tx, m.WorkflowId); err != nil {
			return err
		}
		head, err := latest(ctx, tx, m.WorkflowId)
		if err != nil {
			return err
		}
		if m.Revision != head.Revision {
			return rpcError(connect.CodeAborted, "memory changed; refresh before saving")
		}
		saved, err = appendMemory(ctx, tx, m.WorkflowId, m.Markdown, m.Revision)
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SaveMemoryResponse{Memory: saved}), nil
}

func (s *Service) ListMemory(ctx context.Context, r *connect.Request[v1.ListMemoryRequest]) (*connect.Response[v1.ListMemoryResponse], error) {
	m := r.Msg
	if !validID(m.WorkflowId) || !validText(m.Query, 512) {
		return nil, invalid("invalid memory query")
	}
	before := uint64(1) << 32
	if m.PageToken != "" {
		n, err := strconv.ParseUint(m.PageToken, 10, 32)
		if err != nil || n == 0 {
			return nil, invalid("invalid page token")
		}
		before = n
	}
	rows, err := s.DB.Pool.Query(ctx, `SELECT revision,markdown,created_at FROM memory JOIN workflows USING(workflow_id)
 WHERE owner_id=$1 AND workflow_id=$2 AND ($3='' OR to_tsvector('simple',markdown) @@ plainto_tsquery('simple',$3))
 AND revision<$4 AND membership_id = $6::uuid ORDER BY revision DESC LIMIT $5`, owner(ctx), m.WorkflowId, strings.TrimSpace(m.Query), before, pageSize+1, membership(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := new(v1.ListMemoryResponse)
	for rows.Next() {
		if len(out.Memories) == pageSize {
			out.NextPageToken = strconv.FormatUint(uint64(out.Memories[pageSize-1].Revision), 10)
			break
		}
		mem := new(v1.Memory)
		var created time.Time
		if err := rows.Scan(&mem.Revision, &mem.Markdown, &created); err != nil {
			return nil, err
		}
		mem.CreatedAt = timestamppb.New(created)
		out.Memories = append(out.Memories, mem)
	}
	return connect.NewResponse(out), rows.Err()
}
