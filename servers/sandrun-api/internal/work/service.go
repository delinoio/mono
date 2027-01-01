// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/authz"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

const directRunnerVisibility = `(request_id IS NULL OR request_delegated IS FALSE)`

// The complement of directRunnerVisibility: runners with a delegated or
// unknown binding classification that direct views omit.
const hiddenRunnerVisibility = `(request_id IS NOT NULL AND request_delegated IS NOT FALSE)`

func (h *Handler) requireDirectRequest(ctx context.Context, query db.Querier, id string) error {
	// Historical projection tests purge the request table during repair.
	// Hosted requests must prove direct ownership.
	if h.e.svc.Fixture != nil || id == "" {
		return nil
	}
	var direct bool
	if err := query.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM requests WHERE request_id=$1 AND session_client='')`, id).Scan(&direct); err != nil {
		return err
	}
	if !direct {
		return api.ErrNotFound("request")
	}
	return nil
}

// Handler serves WorkService.
type Handler struct {
	e          *Engine
	watch      WatchQueueTiming
	watchSlots watchQueueSlots
}

var _ sandrunv1connect.WorkServiceHandler = (*Handler)(nil)

const (
	offsetTokenPrefix = "o1:"
	queueTokenPrefix  = "q1:"
	mixedTokenPrefix  = "m1:"
)

// effectiveQueueTimeSQL is the time that orders an open request in
// ListRequests and its page tokens. It matches Request.effectiveQueueTime and
// the dispatcher queue order: the stored queue order time, or for rows and
// writes of older instances the resume queue time, then the queue time.
const effectiveQueueTimeSQL = `COALESCE(queue_order_time, resume_queue_time, queue_time)`

// requestListOrder is the order of a ListRequests result, which selects the
// format of its page token.
type requestListOrder uint8

const (
	// requestListOpen holds only open states, in queue order (q1 tokens).
	requestListOpen requestListOrder = iota
	// requestListMixed holds open states in queue order, then ended states,
	// newest first (m1 tokens).
	requestListMixed
	// requestListEnded holds only ended states, newest first (o1 tokens).
	requestListEnded
)

// requestSection is the part of a request list that a page boundary is in. The
// values are the section field of an m1 token.
type requestSection string

const (
	requestSectionOpen  requestSection = "o"
	requestSectionEnded requestSection = "e"
)

// requestPageBoundary is the sort key of the last request of a page. The open
// section uses priority and effective queue time, the ended section uses
// endTime.
type requestPageBoundary struct {
	section   requestSection
	priority  int16
	queueTime time.Time
	endTime   time.Time
	requestID pgtype.UUID
}

func requestListOrderOf(states []int16) requestListOrder {
	// A nil filter selects every state.
	if states == nil {
		return requestListMixed
	}
	isOpen := func(state int16) bool { return slices.Contains(openRequestStates, state) }
	switch {
	case len(states) > 0 && !slices.ContainsFunc(states, func(state int16) bool { return !isOpen(state) }):
		return requestListOpen
	case slices.ContainsFunc(states, isOpen):
		return requestListMixed
	default:
		return requestListEnded
	}
}

func encodePageToken(payload string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(payload))
}

func offsetToken(n int) string {
	return encodePageToken(offsetTokenPrefix + strconv.Itoa(n))
}

func queueKey(r *Request) string {
	return strconv.Itoa(int(r.Priority)) + "," + r.effectiveQueueTime().UTC().Format(time.RFC3339Nano) + "," + r.ID
}

func queueToken(r *Request) string {
	return encodePageToken(queueTokenPrefix + queueKey(r))
}

func mixedToken(r *Request) string {
	if !RequestTerminal(r.State) {
		return encodePageToken(mixedTokenPrefix + string(requestSectionOpen) + "," + queueKey(r))
	}
	// Every write of a terminal state also sets end_time.
	return encodePageToken(mixedTokenPrefix + string(requestSectionEnded) + "," + r.EndTime.UTC().Format(time.RFC3339Nano) + "," + r.ID)
}

func parseRequestID(value string) (pgtype.UUID, bool) {
	var id pgtype.UUID
	ok := id.Scan(value) == nil && id.String() == value
	return id, ok
}

// queuePriority reports whether value is a priority that a queued request can
// have: one of the defined priorities, not PRIORITY_UNSPECIFIED. The int16
// width of the stored column is not the domain of the queue key.
func queuePriority(value int64) bool {
	switch sandrunv1.Priority(value) {
	case sandrunv1.Priority_PRIORITY_HIGH, sandrunv1.Priority_PRIORITY_NORMAL, sandrunv1.Priority_PRIORITY_LOW:
		return true
	}
	return false
}

func parseQueueBoundary(parts []string) (*requestPageBoundary, bool) {
	if len(parts) != 3 {
		return nil, false
	}
	priority, priorityErr := strconv.ParseInt(parts[0], 10, 16)
	queueTime, timeErr := time.Parse(time.RFC3339Nano, parts[1])
	id, ok := parseRequestID(parts[2])
	if priorityErr != nil || !queuePriority(priority) || timeErr != nil || !ok {
		return nil, false
	}
	return &requestPageBoundary{section: requestSectionOpen, priority: int16(priority), queueTime: queueTime, requestID: id}, true
}

func parseMixedBoundary(value string) (*requestPageBoundary, bool) {
	parts := strings.Split(value, ",")
	switch requestSection(parts[0]) {
	case requestSectionOpen:
		return parseQueueBoundary(parts[1:])
	case requestSectionEnded:
		if len(parts) != 3 {
			return nil, false
		}
		endTime, timeErr := time.Parse(time.RFC3339Nano, parts[1])
		id, ok := parseRequestID(parts[2])
		if timeErr != nil || !ok {
			return nil, false
		}
		return &requestPageBoundary{section: requestSectionEnded, endTime: endTime, requestID: id}, true
	}
	return nil, false
}

// parseRequestPageToken returns the offset for ended requests or
// the boundary of a sort-key token that fits order. An empty token returns
// neither.
func parseRequestPageToken(token string, order requestListOrder) (offset int, boundary *requestPageBoundary, err error) {
	if token == "" {
		return 0, nil, nil
	}
	invalid := api.ErrInvalidf("invalid page_token")
	raw, decodeErr := base64.RawURLEncoding.DecodeString(token)
	if decodeErr != nil {
		return 0, nil, invalid
	}
	if value, ok := strings.CutPrefix(string(raw), offsetTokenPrefix); ok && order == requestListEnded {
		n, parseErr := strconv.Atoi(value)
		if parseErr != nil || n < 0 {
			return 0, nil, invalid
		}
		return n, nil, nil
	}
	ok := false
	if value, found := strings.CutPrefix(string(raw), queueTokenPrefix); found && order == requestListOpen {
		boundary, ok = parseQueueBoundary(strings.Split(value, ","))
	} else if value, found := strings.CutPrefix(string(raw), mixedTokenPrefix); found && order == requestListMixed {
		boundary, ok = parseMixedBoundary(value)
	}
	if !ok {
		return 0, nil, invalid
	}
	return 0, boundary, nil
}

// RequestStateFilter returns the SQL state filter for requests and dev sessions.
func RequestStateFilter(states []sandrunv1.RequestState, includeEnded bool) ([]int16, error) {
	return stateList(states, "RequestState", sandrunv1.RequestState_name, openRequestStates, includeEnded)
}

func stateList[T ~int32](states []T, enum string, names map[int32]string, open []int16, includeEnded bool) ([]int16, error) {
	if len(states) > 0 {
		out := make([]int16, len(states))
		for i, s := range states {
			if err := api.DefinedEnum("states", enum, s, names); err != nil {
				return nil, err
			}
			out[i] = int16(s)
		}
		slices.Sort(out)
		out = slices.Compact(out)
		return out, nil
	}
	if includeEnded {
		return nil, nil
	}
	return open, nil
}

// ListRequests lists requests: the open ones in queue order first, then the
// ended ones, newest first.
func (h *Handler) ListRequests(ctx context.Context, req *connect.Request[sandrunv1.ListRequestsRequest]) (*connect.Response[sandrunv1.ListRequestsResponse], error) {
	s := h.e.svc
	m := req.Msg
	c, err := s.Authorize(ctx, s.DB.Pool, m.GetOrganizationId(), authz.ActionRead)
	if err != nil {
		return nil, err
	}
	limit, _, err := api.PageArgs(m.GetPageSize(), "")
	if err != nil {
		return nil, err
	}
	profileID := ""
	if m.GetRunnerProfileId() != "" {
		if profileID, err = api.NormalizeID("runner_profile_id", m.GetRunnerProfileId()); err != nil {
			return nil, err
		}
	}
	kind := m.GetKind()
	if err := api.DefinedEnum("kind", "WorkloadKind", kind, sandrunv1.WorkloadKind_name); err != nil {
		return nil, err
	}
	states, err := RequestStateFilter(m.GetStates(), m.GetIncludeEnded())
	if err != nil {
		return nil, err
	}
	order := requestListOrderOf(states)
	offset, boundary, err := parseRequestPageToken(m.GetPageToken(), order)
	if err != nil {
		return nil, err
	}
	query := "SELECT " + requestColumns + ` FROM requests
		WHERE organization_id = $1 AND session_client='' AND ($2 = '' OR runner_profile_id::text = $2) AND ($3 = 0 OR kind = $3) AND ($4::smallint[] IS NULL OR state = ANY($4))`
	args := []any{c.OrganizationID, profileID, int16(kind), states, limit}
	const historyOrder = `
		ORDER BY (state IN (4, 5, 6, 7)),
			CASE WHEN state NOT IN (4, 5, 6, 7) THEN priority END, CASE WHEN state NOT IN (4, 5, 6, 7) THEN ` + effectiveQueueTimeSQL + ` END,
			CASE WHEN state IN (4, 5, 6, 7) THEN end_time END DESC, request_id
		LIMIT $5`
	switch order {
	case requestListEnded:
		query += historyOrder + " OFFSET $6"
		args = append(args, offset)
	case requestListOpen:
		if boundary != nil {
			query += " AND (priority, " + effectiveQueueTimeSQL + ", request_id) > ($6::smallint, $7::timestamptz, $8::uuid)"
			args = append(args, boundary.priority, boundary.queueTime, boundary.requestID)
		}
		query += " ORDER BY priority, " + effectiveQueueTimeSQL + ", request_id LIMIT $5"
	default:
		// A request that ends between pages moves from the open part to the
		// ended part. A sort-key boundary keeps the rows after it in place,
		// where an offset would skip one.
		switch {
		case boundary == nil:
		case boundary.section == requestSectionOpen:
			query += " AND (state IN (4, 5, 6, 7) OR (priority, " + effectiveQueueTimeSQL + ", request_id) > ($6::smallint, $7::timestamptz, $8::uuid))"
			args = append(args, boundary.priority, boundary.queueTime, boundary.requestID)
		default:
			query += " AND state IN (4, 5, 6, 7) AND (end_time < $6::timestamptz OR (end_time = $6::timestamptz AND request_id > $7::uuid))"
			args = append(args, boundary.endTime, boundary.requestID)
		}
		query += historyOrder
	}
	// Select and decorate in one snapshot: a retention delete between the two
	// reads must not return a request without its details.
	tx, err := s.DB.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, s.Internal(ctx, "list requests", err)
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, s.Internal(ctx, "list requests", err)
	}
	defer rows.Close()
	resp := &sandrunv1.ListRequestsResponse{}
	var last *Request
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, s.Internal(ctx, "list requests", err)
		}
		resp.Requests = append(resp.Requests, r.Proto())
		last = r
	}
	if err := rows.Err(); err != nil {
		return nil, s.Internal(ctx, "list requests", err)
	}
	rows.Close()
	h.e.decorateBestEffort(ctx, tx, c.OrganizationID, resp.Requests...)
	if len(resp.Requests) == int(limit) {
		switch order {
		case requestListEnded:
			resp.NextPageToken = offsetToken(offset + int(limit))
		case requestListOpen:
			resp.NextPageToken = queueToken(last)
		default:
			resp.NextPageToken = mixedToken(last)
		}
	}
	return connect.NewResponse(resp), nil
}

func (h *Handler) GetRequest(ctx context.Context, req *connect.Request[sandrunv1.GetRequestRequest]) (*connect.Response[sandrunv1.GetRequestResponse], error) {
	s := h.e.svc
	c, err := s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionRead)
	if err != nil {
		return nil, err
	}
	id, err := api.NormalizeID("request_id", req.Msg.GetRequestId())
	if err != nil {
		return nil, err
	}
	// Read and decorate in one snapshot (see ListRequests).
	tx, err := s.DB.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, s.Internal(ctx, "get request", err)
	}
	defer tx.Rollback(ctx)
	if err := h.requireDirectRequest(ctx, tx, id); err != nil {
		return nil, s.Internal(ctx, "check request visibility", err)
	}
	r, err := h.e.GetRequest(ctx, tx, c.OrganizationID, id)
	if err != nil {
		return nil, s.Internal(ctx, "get request", err)
	}
	out := r.Proto()
	h.e.decorateBestEffort(ctx, tx, c.OrganizationID, out)
	return connect.NewResponse(&sandrunv1.GetRequestResponse{Request: out}), nil
}

// CancelRequest ends a QUEUED request with CANCELED and CANCELED_BY_USER.
func (h *Handler) CancelRequest(ctx context.Context, req *connect.Request[sandrunv1.CancelRequestRequest]) (*connect.Response[sandrunv1.CancelRequestResponse], error) {
	e := h.e
	s := e.svc
	var out *Request
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		c, err := s.Authorize(ctx, tx, req.Msg.GetOrganizationId(), authz.ActionCancelRequest)
		if err != nil {
			return err
		}
		id, err := api.NormalizeID("request_id", req.Msg.GetRequestId())
		if err != nil {
			return err
		}
		if err := api.LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
			return err
		}
		if err := s.RecheckMembershipLocked(ctx, tx, c, authz.ActionCancelRequest); err != nil {
			return err
		}
		if err := h.requireDirectRequest(ctx, tx, id); err != nil {
			return err
		}
		if _, err := e.GetRequest(ctx, tx, c.OrganizationID, id); err != nil {
			return err
		}
		// Check the state under the row lock that the end takes, so a
		// dispatch or another cancellation that changes the request
		// meanwhile is seen.
		cur, err := e.LockRequest(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur.State != reqQueued {
			return api.ErrPrecondition("only a QUEUED request can be canceled")
		}
		// A requeue increments the count, so a mismatch means the caller
		// confirmed an earlier attempt of this request.
		if req.Msg.ExpectedStartAttempts != nil && cur.StartAttempts != req.Msg.GetExpectedStartAttempts() {
			return api.ErrPrecondition("the request was requeued after you confirmed this action")
		}
		out, _, err = e.endRequestTx(ctx, tx, id, RequestEnd{State: reqCanceled, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER})
		if err != nil {
			return err
		}
		return s.WriteAudit(ctx, tx, api.AuditEvent{
			OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_REQUEST_CANCELED, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_REQUEST, TargetID: id, SubjectUserID: cur.OwnerUserID,
		})
	})
	if err != nil {
		return nil, s.Internal(ctx, "cancel request", err)
	}
	msg := out.Proto()
	e.decorateBestEffort(ctx, s.DB.Pool, out.OrganizationID, msg)
	return connect.NewResponse(&sandrunv1.CancelRequestResponse{Request: msg}), nil
}

func (h *Handler) ListRunners(ctx context.Context, req *connect.Request[sandrunv1.ListRunnersRequest]) (*connect.Response[sandrunv1.ListRunnersResponse], error) {
	s := h.e.svc
	m := req.Msg
	c, err := s.Authorize(ctx, s.DB.Pool, m.GetOrganizationId(), authz.ActionRead)
	if err != nil {
		return nil, err
	}
	limit, after, err := api.PageArgs(m.GetPageSize(), m.GetPageToken())
	if err != nil {
		return nil, err
	}
	profileID := ""
	if m.GetRunnerProfileId() != "" {
		if profileID, err = api.NormalizeID("runner_profile_id", m.GetRunnerProfileId()); err != nil {
			return nil, err
		}
	}
	states, err := stateList(m.GetStates(), "RunnerState", sandrunv1.RunnerState_name, openRunnerStates, m.GetIncludeEnded())
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Pool.Query(ctx, "SELECT "+runnerColumns+` FROM runners
		WHERE organization_id = $1 AND `+directRunnerVisibility+` AND runner_id > $2 AND ($3 = '' OR runner_profile_id::text = $3) AND ($4::smallint[] IS NULL OR state = ANY($4))
		ORDER BY runner_id LIMIT $5`, c.OrganizationID, api.AfterKey(after), profileID, states, limit)
	if err != nil {
		return nil, s.Internal(ctx, "list runners", err)
	}
	defer rows.Close()
	resp := &sandrunv1.ListRunnersResponse{}
	last := ""
	for rows.Next() {
		r, err := scanRunner(rows)
		if err != nil {
			return nil, s.Internal(ctx, "list runners", err)
		}
		resp.Runners = append(resp.Runners, r.Proto())
		last = r.ID
	}
	if err := rows.Err(); err != nil {
		return nil, s.Internal(ctx, "list runners", err)
	}
	resp.NextPageToken = api.NextPageToken(len(resp.Runners), limit, last)
	return connect.NewResponse(resp), nil
}

func getDirectRunner(ctx context.Context, q db.Querier, orgID, id string, lock bool) (*Runner, error) {
	// Keep the row selection and lock ahead of the long projection so they
	// remain visible in PostgreSQL activity reports that truncate queries.
	selected := `SELECT * FROM runners WHERE organization_id = $1 AND runner_id = $2`
	if lock {
		selected += ` FOR UPDATE`
	}
	var visible bool
	r, err := scanRunner(q.QueryRow(ctx, `WITH selected_runner AS (`+selected+`)
		SELECT `+runnerColumns+`, `+directRunnerVisibility+` FROM selected_runner AS runners`, orgID, id), &visible)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, api.ErrNotFound("runner")
	}
	if err != nil {
		return nil, err
	}
	if !visible {
		return nil, api.ErrNotFound("request")
	}
	return r, nil
}

func (h *Handler) GetRunner(ctx context.Context, req *connect.Request[sandrunv1.GetRunnerRequest]) (*connect.Response[sandrunv1.GetRunnerResponse], error) {
	s := h.e.svc
	c, err := s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionRead)
	if err != nil {
		return nil, err
	}
	id, err := api.NormalizeID("runner_id", req.Msg.GetRunnerId())
	if err != nil {
		return nil, err
	}
	r, err := getDirectRunner(ctx, s.DB.Pool, c.OrganizationID, id, false)
	if err != nil {
		return nil, s.Internal(ctx, "get runner", err)
	}
	return connect.NewResponse(&sandrunv1.GetRunnerResponse{Runner: r.Proto()}), nil
}

// DeleteRunner deletes a runner and its sandbox; the work in it ends.
func (h *Handler) DeleteRunner(ctx context.Context, req *connect.Request[sandrunv1.DeleteRunnerRequest]) (*connect.Response[sandrunv1.DeleteRunnerResponse], error) {
	e := h.e
	s := e.svc
	var d *Deletion
	var cur *Runner
	var orgID string
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		c, err := s.Authorize(ctx, tx, req.Msg.GetOrganizationId(), authz.ActionDeleteRunner)
		if err != nil {
			return err
		}
		orgID = c.OrganizationID
		id, err := api.NormalizeID("runner_id", req.Msg.GetRunnerId())
		if err != nil {
			return err
		}
		if err := api.LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
			return err
		}
		if err := s.RecheckMembershipLocked(ctx, tx, c, authz.ActionDeleteRunner); err != nil {
			return err
		}
		if cur, err = getDirectRunner(ctx, tx, c.OrganizationID, id, true); err != nil {
			return err
		}
		deleted, _, _, err := e.deleteLockedRunnerTx(ctx, tx, cur, sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER, DeleteByUser)
		if err != nil || deleted == nil {
			return err
		}
		d = &Deletion{runner: deleted}
		return s.WriteAudit(ctx, tx, api.AuditEvent{
			OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_DELETED, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_RUNNER, TargetID: id,
		})
	})
	if err != nil {
		return nil, s.Internal(ctx, "delete runner", err)
	}
	r := e.FinishDeletion(ctx, d)
	if r == nil {
		r, err = e.GetRunner(ctx, s.DB.Pool, orgID, cur.ID)
		if err != nil {
			return nil, s.Internal(ctx, "delete runner", err)
		}
	}
	return connect.NewResponse(&sandrunv1.DeleteRunnerResponse{Runner: r.Proto()}), nil
}

func deviceState(s ownsandv1.DeviceState) sandrunv1.DeviceState {
	switch s {
	case ownsandv1.DeviceState_DEVICE_STATE_ONLINE:
		return sandrunv1.DeviceState_DEVICE_STATE_ONLINE
	case ownsandv1.DeviceState_DEVICE_STATE_OFFLINE:
		return sandrunv1.DeviceState_DEVICE_STATE_OFFLINE
	}
	return sandrunv1.DeviceState_DEVICE_STATE_UNSPECIFIED
}

// GetCapacity returns the OwnSand devices of the link with the SandRun runners
// on each device by state.
func (h *Handler) GetCapacity(ctx context.Context, req *connect.Request[sandrunv1.GetCapacityRequest]) (*connect.Response[sandrunv1.GetCapacityResponse], error) {
	e := h.e
	s := e.svc
	c, err := s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionRead)
	if err != nil {
		return nil, err
	}
	client, _, err := e.links.Client(ctx, c.OrganizationID)
	if err != nil {
		return nil, s.Internal(ctx, "get capacity", err)
	}
	devices, err := ownsandclient.ListDevicesForCapacity(ctx, client)
	if err != nil {
		// A caller context that has ended makes the SDK answer with a Connect
		// deadline_exceeded or canceled code. That is not an OwnSand outage,
		// so return the context error and let Service.Internal map it to the
		// caller's own deadline_exceeded or canceled status.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, s.Internal(ctx, "get capacity", fmt.Errorf("list devices: %w", ctxErr))
		}
		var upstream *connect.Error
		if !errors.As(err, &upstream) {
			return nil, s.Internal(ctx, "get capacity", err)
		}
		switch upstream.Code() {
		case connect.CodeUnavailable, connect.CodeDeadlineExceeded:
			return nil, api.ErrUnavailable("OwnSand is unavailable; try again")
		case connect.CodeUnauthenticated, connect.CodePermissionDenied:
			if connect.IsWireError(upstream) {
				return nil, api.ErrPrecondition("OwnSand rejected the API key used for this capacity request.")
			}
			if upstream.Code() == connect.CodeUnauthenticated {
				return nil, api.ErrUnavailable("OwnSand is unavailable; try again")
			}
		case connect.CodeResourceExhausted:
			return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("OwnSand: "+upstream.Message()))
		}
		// The OwnSand SDK redacts the credential from the message. Log the code
		// and message without passing the upstream Connect error to Service.Internal.
		return nil, s.Internal(ctx, "get capacity", fmt.Errorf("list devices: OwnSand answered %s: %s", upstream.Code(), upstream.Message()))
	}
	rows, err := s.DB.Pool.Query(ctx, `SELECT ownsand_device_id, state, count(*),
		SUM(CASE WHEN `+hiddenRunnerVisibility+` THEN 1 ELSE 0 END)
		FROM runners WHERE organization_id = $1 AND state = ANY($2) AND ownsand_device_id <> ''
		GROUP BY ownsand_device_id, state ORDER BY ownsand_device_id, state`, c.OrganizationID, openRunnerStates)
	if err != nil {
		return nil, s.Internal(ctx, "get capacity", err)
	}
	counts := map[string][]*sandrunv1.RunnerStateCount{}
	delegatedCounts := map[string][]*sandrunv1.RunnerStateCount{}
	for rows.Next() {
		var device string
		var state int16
		var n int32
		var delegated int64
		if err := rows.Scan(&device, &state, &n, &delegated); err != nil {
			rows.Close()
			return nil, s.Internal(ctx, "get capacity", err)
		}
		count := &sandrunv1.RunnerStateCount{State: sandrunv1.RunnerState(state), Count: n}
		counts[device] = append(counts[device], count)
		if delegated > 0 {
			delegatedCounts[device] = append(delegatedCounts[device], &sandrunv1.RunnerStateCount{State: sandrunv1.RunnerState(state), Count: int32(delegated)})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, s.Internal(ctx, "get capacity", err)
	}
	resp := &sandrunv1.GetCapacityResponse{}
	for _, d := range devices {
		l, a := d.GetLimits(), d.GetAllocation()
		var load *sandrunv1.DeviceHostLoad
		if h := d.GetHostLoad(); h != nil {
			load = &sandrunv1.DeviceHostLoad{CpuBusyPerMille: h.CpuBusyPerMille, AvailableMemoryMib: h.AvailableMemoryMib, SampleTime: h.GetSampleTime()}
		}
		resp.Devices = append(resp.Devices, &sandrunv1.DeviceCapacity{
			HostLoad: load, NewWorkPaused: d.GetNewWorkPaused(),
			OwnsandDeviceId: d.GetDeviceId(), Name: d.GetName(), State: deviceState(d.GetState()),
			HostOs: label(d.GetHostOs(), "HOST_OS_"), Arch: label(d.GetArch(), "ARCH_"),
			Limits:             &sandrunv1.DeviceLimits{VcpuCount: l.GetVcpuCount(), MemoryMib: l.GetMemoryMib(), DiskGib: l.GetDiskGib(), VcpuOvercommitPercent: l.GetVcpuOvercommitPercent()},
			EffectiveVcpuLimit: d.GetEffectiveVcpuLimitCount(),
			Allocation:         &sandrunv1.DeviceAllocation{VcpuCount: a.GetVcpuTotalCount(), MemoryMib: a.GetMemoryMib(), DiskGib: a.GetDiskGib(), MacosGuestCount: a.GetMacosGuestCount()},
			Runners:            counts[d.GetDeviceId()],
			DelegatedRunners:   delegatedCounts[d.GetDeviceId()],
		})
	}
	return connect.NewResponse(resp), nil
}
