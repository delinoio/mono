// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/authz"
)

// Stream limits of WatchQueue (protos contract).
const (
	watchStreamsPerUser = 16
	watchKeepalive      = 25 * time.Second
	watchLifetime       = 13*time.Minute + 30*time.Second
	watchWriteGrace     = 15 * time.Second
	watchPoll           = time.Second
)

// WatchQueueTiming overrides stream intervals and the concurrency limit in tests.
// Zero fields use the production values.
type WatchQueueTiming struct {
	Keepalive, Lifetime, WriteGrace, Poll time.Duration
	StreamsPerUser                        int
	// Now is the clock that each event send compares with the rotation
	// deadline. The deadline itself and its timers stay on the wall clock.
	Now func() time.Time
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
// section uses priority and queueTime, the ended section uses endTime.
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
	return strconv.Itoa(int(r.Priority)) + "," + r.QueueTime.UTC().Format(time.RFC3339Nano) + "," + r.ID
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

// parseRequestPageToken returns either the offset of an o1 token (byOffset) or
// the boundary of a sort-key token that fits order. An empty token returns
// neither.
func parseRequestPageToken(token string, order requestListOrder) (byOffset bool, offset int, boundary *requestPageBoundary, err error) {
	if token == "" {
		return false, 0, nil, nil
	}
	invalid := api.ErrInvalidf("invalid page_token")
	raw, decodeErr := base64.RawURLEncoding.DecodeString(token)
	if decodeErr != nil {
		return false, 0, nil, invalid
	}
	if value, ok := strings.CutPrefix(string(raw), offsetTokenPrefix); ok {
		n, parseErr := strconv.Atoi(value)
		if parseErr != nil || n < 0 {
			return false, 0, nil, invalid
		}
		return true, n, nil, nil
	}
	ok := false
	if value, found := strings.CutPrefix(string(raw), queueTokenPrefix); found && order == requestListOpen {
		boundary, ok = parseQueueBoundary(strings.Split(value, ","))
	} else if value, found := strings.CutPrefix(string(raw), mixedTokenPrefix); found && order == requestListMixed {
		boundary, ok = parseMixedBoundary(value)
	}
	if !ok {
		return false, 0, nil, invalid
	}
	return false, 0, boundary, nil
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
	byOffset, offset, boundary, err := parseRequestPageToken(m.GetPageToken(), order)
	if err != nil {
		return nil, err
	}
	// Offsets page the ended-only lists, whose rows only gain newer ones at
	// the front. Other lists keep the offset of an existing o1 token.
	byOffset = byOffset || order == requestListEnded

	query := "SELECT " + requestColumns + ` FROM requests
		WHERE organization_id = $1 AND ($2 = '' OR runner_profile_id::text = $2) AND ($3 = 0 OR kind = $3) AND ($4::smallint[] IS NULL OR state = ANY($4))`
	args := []any{c.OrganizationID, profileID, int16(kind), states, limit}
	const historyOrder = `
		ORDER BY (state IN (4, 5, 6, 7)),
			CASE WHEN state NOT IN (4, 5, 6, 7) THEN priority END, CASE WHEN state NOT IN (4, 5, 6, 7) THEN queue_time END,
			CASE WHEN state IN (4, 5, 6, 7) THEN end_time END DESC, request_id
		LIMIT $5`
	switch {
	case byOffset:
		query += historyOrder + " OFFSET $6"
		args = append(args, offset)
	case order == requestListOpen:
		if boundary != nil {
			query += " AND (priority, queue_time, request_id) > ($6::smallint, $7::timestamptz, $8::uuid)"
			args = append(args, boundary.priority, boundary.queueTime, boundary.requestID)
		}
		query += " ORDER BY priority, queue_time, request_id LIMIT $5"
	default:
		// A request that ends between pages moves from the open part to the
		// ended part. A sort-key boundary keeps the rows after it in place,
		// where an offset would skip one.
		switch {
		case boundary == nil:
		case boundary.section == requestSectionOpen:
			query += " AND (state IN (4, 5, 6, 7) OR (priority, queue_time, request_id) > ($6::smallint, $7::timestamptz, $8::uuid))"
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
		switch {
		case byOffset:
			resp.NextPageToken = offsetToken(offset + int(limit))
		case order == requestListOpen:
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
			return api.ErrPrecondition("the request start attempts changed since the confirmation")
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
	e.releaseClaim(context.WithoutCancel(ctx), out)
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
		WHERE organization_id = $1 AND runner_id > $2 AND ($3 = '' OR runner_profile_id::text = $3) AND ($4::smallint[] IS NULL OR state = ANY($4))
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
	r, err := h.e.GetRunner(ctx, s.DB.Pool, c.OrganizationID, id)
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
		if cur, err = e.GetRunner(ctx, tx, c.OrganizationID, id); err != nil {
			return err
		}
		d, err = e.DeleteRunnerTx(ctx, tx, c.OrganizationID, id, sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER, DeleteByUser)
		if err != nil || d == nil {
			return err
		}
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
	devices, err := client.ListDevices(ctx)
	if err != nil {
		// A caller context that has ended makes the SDK answer with a Connect
		// deadline_exceeded or canceled code. That is not an OwnSand outage,
		// so return the context error and let Service.Internal map it to the
		// caller's own deadline_exceeded or canceled status.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, s.Internal(ctx, "get capacity", fmt.Errorf("list devices: %w", ctxErr))
		}
		if isCode(err, connect.CodeUnavailable) || isCode(err, connect.CodeDeadlineExceeded) {
			return nil, api.ErrUnavailable("OwnSand is unavailable; try again")
		}
		if rejected(err, connect.CodeUnauthenticated) {
			return nil, api.ErrPrecondition("OwnSand rejected the API key used for this capacity request.")
		}
		return nil, s.Internal(ctx, "get capacity", err)
	}
	rows, err := s.DB.Pool.Query(ctx, `SELECT ownsand_device_id, state, count(*) FROM runners WHERE organization_id = $1 AND state = ANY($2) AND ownsand_device_id <> ''
		GROUP BY ownsand_device_id, state ORDER BY ownsand_device_id, state`, c.OrganizationID, openRunnerStates)
	if err != nil {
		return nil, s.Internal(ctx, "get capacity", err)
	}
	counts := map[string][]*sandrunv1.RunnerStateCount{}
	for rows.Next() {
		var device string
		var state int16
		var n int32
		if err := rows.Scan(&device, &state, &n); err != nil {
			rows.Close()
			return nil, s.Internal(ctx, "get capacity", err)
		}
		counts[device] = append(counts[device], &sandrunv1.RunnerStateCount{State: sandrunv1.RunnerState(state), Count: n})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, s.Internal(ctx, "get capacity", err)
	}
	resp := &sandrunv1.GetCapacityResponse{}
	for _, d := range devices {
		l, a := d.GetLimits(), d.GetAllocation()
		allocatedVCPU := int64(a.GetVcpuCount())
		if a != nil && a.VcpuTotalCount != nil {
			allocatedVCPU = a.GetVcpuTotalCount()
		}
		effectiveVCPULimit := d.GetEffectiveVcpuLimitCount()
		// Older OwnSand servers omit the exact scalar, which Protobuf decodes as zero.
		if legacyLimit := d.GetEffectiveVcpuLimit(); effectiveVCPULimit == 0 && legacyLimit > 0 {
			effectiveVCPULimit = int64(legacyLimit)
		}
		resp.Devices = append(resp.Devices, &sandrunv1.DeviceCapacity{
			OwnsandDeviceId: d.GetDeviceId(), Name: d.GetName(), State: deviceState(d.GetState()),
			HostOs: label(d.GetHostOs(), "HOST_OS_"), Arch: label(d.GetArch(), "ARCH_"),
			Limits:             &sandrunv1.DeviceLimits{VcpuCount: l.GetVcpuCount(), MemoryMib: l.GetMemoryMib(), DiskGib: l.GetDiskGib(), VcpuOvercommitPercent: l.GetVcpuOvercommitPercent()},
			EffectiveVcpuLimit: effectiveVCPULimit,
			Allocation:         &sandrunv1.DeviceAllocation{VcpuCount: allocatedVCPU, MemoryMib: a.GetMemoryMib(), DiskGib: a.GetDiskGib(), MacosGuestCount: a.GetMacosGuestCount()},
			Runners:            counts[d.GetDeviceId()],
		})
	}
	return connect.NewResponse(resp), nil
}

type watchQueueRotationKey struct{}

type watchQueueSlotHoldKey struct{}

// watchQueueSlotHold carries the admission slot from WatchQueue to the HTTP
// wrapper. The user ID is known only after Authorize inside the handler, but
// Connect writes and flushes the final status after the handler returns, so
// the wrapper releases the slot once the whole response has finished.
type watchQueueSlotHold struct {
	mu      sync.Mutex
	release func()
}

func (h *watchQueueSlotHold) set(release func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.release = release
}

// done releases the held slot at most once.
func (h *watchQueueSlotHold) done() {
	h.mu.Lock()
	release := h.release
	h.release = nil
	h.mu.Unlock()
	if release != nil {
		release()
	}
}

var (
	errWatchQueueRotation   = errors.New("watch queue rotation")
	errWatchMembershipEnded = errors.New("watch queue membership ended")
)

func (h *Handler) withWatchQueueDeadline(next http.Handler, errorWriter *connect.ErrorWriter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		rotateAt := time.Now().Add(h.watch.Lifetime)
		// Connect writes and flushes the final status after WatchQueue returns.
		// Keep the write deadline active until the HTTP handler finishes.
		if err := http.NewResponseController(w).SetWriteDeadline(rotateAt.Add(h.watch.WriteGrace)); err != nil {
			_ = errorWriter.Write(w, req, h.e.svc.Internal(ctx, "set watch queue response write deadline", err))
			return
		}
		// Release the admission slot after the response completes, on a write
		// failure or on a panic, not when the WatchQueue method returns.
		hold := &watchQueueSlotHold{}
		defer hold.done()
		ctx = context.WithValue(ctx, watchQueueRotationKey{}, rotateAt)
		ctx = context.WithValue(ctx, watchQueueSlotHoldKey{}, hold)
		next.ServeHTTP(w, req.WithContext(ctx))
	})
}

// watchQueueSendErr returns why the rotation cutoff stops an event write at
// now, or nil when it does not. It compares now with the absolute rotation
// deadline because the context timer can deliver that deadline late. A caller
// cancellation keeps its own error; otherwise the result is
// errWatchQueueRotation.
func watchQueueSendErr(ctx context.Context, rotateAt, now time.Time) error {
	cause := context.Cause(ctx)
	switch {
	case errors.Is(cause, errWatchQueueRotation):
		return errWatchQueueRotation
	case now.Before(rotateAt):
		// sendWatchQueueEvent stops a canceled call.
		return nil
	case cause != nil:
		return ctx.Err()
	}
	return errWatchQueueRotation
}

// sendWatchQueueEvent starts one application write unless ctx is done. The
// pinned Connect version attempts the response write without checking the
// request context first, and the select in WatchQueue can pick a ready read
// result over ctx.Done(), so this is the only place that keeps a canceled
// stream from submitting another event.
func sendWatchQueueEvent(ctx context.Context, write func(*sandrunv1.WatchQueueResponse) error, msg *sandrunv1.WatchQueueResponse) error {
	// Observe cancellation once, then classify its cause. The rotation timer
	// can fire at any moment, so reading the cause first could see a live
	// context while ctx.Err() already reports the deadline, and the rotation
	// would then surface as a caller deadline instead of the OK rotation stop.
	if err := ctx.Err(); err != nil {
		if errors.Is(context.Cause(ctx), errWatchQueueRotation) {
			return errWatchQueueRotation
		}
		return err
	}
	return write(msg)
}

// WatchQueue streams every open request and runner, then snapshot_complete,
// then changes to either table, including transitions to terminal states.
func (h *Handler) WatchQueue(ctx context.Context, req *connect.Request[sandrunv1.WatchQueueRequest], stream *connect.ServerStream[sandrunv1.WatchQueueResponse]) error {
	s := h.e.svc
	rotateAt, ok := ctx.Value(watchQueueRotationKey{}).(time.Time)
	if !ok {
		return s.Internal(ctx, "get watch queue rotation deadline", http.ErrNotSupported)
	}
	ctx, cancel := context.WithDeadlineCause(ctx, rotateAt, errWatchQueueRotation)
	defer cancel()
	c, err := s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionRead)
	if err != nil {
		// A slow membership lookup can outlast the watch's own rotation
		// deadline. End that stream with OK, as a rotation after the snapshot
		// does, so the client reconnects. A caller deadline or cancellation
		// leaves the cause unset and keeps its status.
		if errors.Is(context.Cause(ctx), errWatchQueueRotation) &&
			(isCode(err, connect.CodeDeadlineExceeded) || isCode(err, connect.CodeCanceled)) {
			return nil
		}
		return err
	}
	admitted, rejected := h.watchSlots.acquire(c.UserID, h.watch.StreamsPerUser, s.Now)
	if !admitted {
		if rejected > 0 {
			s.Logger.WarnContext(ctx, "watch_queue_stream_limit_reached",
				"user_id", c.UserID, "organization_id", c.OrganizationID,
				"limit", h.watch.StreamsPerUser, "rejected", rejected)
		}
		return connect.NewError(connect.CodeResourceExhausted, errors.New("too many open queue watches for this user"))
	}
	if hold, ok := ctx.Value(watchQueueSlotHoldKey{}).(*watchQueueSlotHold); ok {
		hold.set(func() { h.watchSlots.release(c.UserID) })
	} else {
		defer h.watchSlots.release(c.UserID)
	}
	membershipEnded := func() error {
		s.Logger.InfoContext(ctx, "watch_queue_membership_ended",
			slog.String("organization_id", c.OrganizationID), slog.String("membership_id", c.MembershipID))
		return api.ErrNotFound("organization")
	}
	// Only a CREATING runner without a sandbox can disappear without a
	// terminal state when OwnSand rejects CreateSandbox for capacity.
	removable := map[string]*sandrunv1.Runner{}
	// send writes one application event. From the rotation deadline on it
	// refuses to start another write, so a batch that spans the deadline stops
	// between events. Any other canceled context returns its error, so a ready
	// read result cannot start a write such as snapshot_complete after the
	// caller left. A write that is already in progress finishes, or ends at the
	// HTTP write deadline.
	send := func(msg *sandrunv1.WatchQueueResponse) error {
		if err := watchQueueSendErr(ctx, rotateAt, h.watch.Now()); err != nil {
			return err
		}
		return sendWatchQueueEvent(ctx, stream.Send, msg)
	}
	// finish maps a rotation stop to OK so Connect writes the final status and
	// the client reconnects; every other error keeps its status.
	finish := func(err error) error {
		if errors.Is(err, errWatchQueueRotation) {
			return nil
		}
		return err
	}
	emit := func(batch watchBatch) error {
		for _, row := range batch.rows {
			if run := row.msg.GetRunner(); run != nil {
				if run.GetState() == runCreating && run.GetOwnsandSandboxId() == "" {
					removable[run.GetRunnerId()] = run
				} else {
					delete(removable, run.GetRunnerId())
				}
			}
			if err := send(row.msg); err != nil {
				return err
			}
		}
		// The stream has no removal event. Send a removed runner once more
		// as DELETED with CLEAN_UP so the client drops it.
		for _, id := range batch.removed {
			gone := proto.Clone(removable[id]).(*sandrunv1.Runner)
			gone.State, gone.EndReason, gone.EndedAt = runDeleted, sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP, api.Timestamp(s.NowUTC())
			delete(removable, id)
			if err := send(&sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_Runner{Runner: gone}}); err != nil {
				return err
			}
		}
		return nil
	}
	keepalive := time.NewTimer(h.watch.Keepalive)
	defer keepalive.Stop()
	// Every read, the initial snapshot and each later poll, runs in a reader
	// goroutine so that a slow database read cannot delay a due keepalive. At
	// most one read is in flight, so reads never overlap and the reader is the
	// only user of removable while it runs. Only this goroutine calls
	// stream.Send. The reader sends its result on a buffered channel, so it
	// never blocks after this function stops receiving.
	type readResult struct {
		batch watchBatch
		err   error
	}
	readCtx, cancelRead := context.WithCancel(ctx)
	var reader sync.WaitGroup
	defer func() {
		cancelRead()
		reader.Wait()
	}()
	results := make(chan readResult, 1)
	reading := false
	startRead := func(checkpoint string) {
		reading = true
		reader.Add(1)
		go func() {
			defer reader.Done()
			batch, err := h.readWatchBatch(readCtx, c.OrganizationID, c.MembershipID, checkpoint, removable)
			results <- readResult{batch, err}
		}()
	}
	resetKeepalive := func() {
		if !keepalive.Stop() {
			select {
			case <-keepalive.C:
			default:
			}
		}
		keepalive.Reset(h.watch.Keepalive)
	}
	// The initial snapshot is the first read, with an empty checkpoint. Polls
	// start only after its rows and snapshot_complete went out, so no
	// incremental event can precede snapshot_complete. A keepalive may precede
	// the snapshot rows.
	snapshotDone := false
	checkpoint := ""
	startRead(checkpoint)
	ticker := time.NewTicker(h.watch.Poll)
	defer ticker.Stop()
	// A nil channel never fires, which keeps polls off until the snapshot is
	// complete.
	var tick <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			if errors.Is(context.Cause(ctx), errWatchQueueRotation) {
				// The stream ends before 14 minutes with an OK status; the
				// client reconnects.
				return nil
			}
			return ctx.Err()
		case <-tick:
			if !reading {
				startRead(checkpoint)
			}
		case <-keepalive.C:
			if err := send(&sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_Keepalive{Keepalive: &sandrunv1.WatchQueueKeepalive{}}}); err != nil {
				return finish(err)
			}
			keepalive.Reset(h.watch.Keepalive)
		case result := <-results:
			reading = false
			if result.err != nil {
				if errors.Is(result.err, errWatchMembershipEnded) {
					return membershipEnded()
				}
				if ctx.Err() != nil {
					continue
				}
				return s.Internal(ctx, "watch queue", result.err)
			}
			if err := emit(result.batch); err != nil {
				return finish(err)
			}
			checkpoint = result.batch.snapshot
			if !snapshotDone {
				if err := send(&sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_SnapshotComplete{SnapshotComplete: &sandrunv1.WatchQueueSnapshotComplete{}}}); err != nil {
					return finish(err)
				}
				snapshotDone = true
				tick = ticker.C
				ticker.Reset(h.watch.Poll)
				resetKeepalive()
			} else if len(result.batch.rows) > 0 || len(result.batch.removed) > 0 {
				// Any event counts as a heartbeat; restart the keepalive window.
				resetKeepalive()
			}
		}
	}
}

type watchRow struct {
	seq int64
	msg *sandrunv1.WatchQueueResponse
}

type watchBatch struct {
	snapshot string
	rows     []watchRow
	removed  []string
}

// The current read only returns visible row versions. A version is new to the
// stream if its writer was in progress or its transaction ID was at or above
// the previous snapshot's upper bound. Both predicates can use the same index.
const watchChangedCondition = `watch_xact_id IS NOT NULL AND (
	watch_xact_id >= pg_snapshot_xmax($2::text::pg_snapshot)
	OR watch_xact_id = ANY(ARRAY(SELECT pg_snapshot_xip($2::text::pg_snapshot)))
)`

func (h *Handler) readWatchBatch(ctx context.Context, orgID, membershipID, checkpoint string, removable map[string]*sandrunv1.Runner) (watchBatch, error) {
	s := h.e.svc
	tx, err := s.DB.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return watchBatch{}, err
	}
	defer tx.Rollback(ctx)

	// Check the original membership in the snapshot that supplies the events.
	var present int
	if err := tx.QueryRow(ctx, "SELECT 1 FROM memberships WHERE membership_id = $1 AND organization_id = $2", membershipID, orgID).Scan(&present); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return watchBatch{}, errWatchMembershipEnded
		}
		return watchBatch{}, err
	}

	var batch watchBatch
	if err := tx.QueryRow(ctx, "SELECT pg_current_snapshot()::text").Scan(&batch.snapshot); err != nil {
		return watchBatch{}, err
	}
	cond := watchChangedCondition
	reqArgs, runArgs := []any{orgID, checkpoint}, []any{orgID, checkpoint}
	if checkpoint == "" {
		cond = "state = ANY($2)"
		reqArgs, runArgs = []any{orgID, openRequestStates}, []any{orgID, openRunnerStates}
	}
	rows, err := tx.Query(ctx, "SELECT "+requestColumns+" FROM requests WHERE organization_id = $1 AND "+cond, reqArgs...)
	if err != nil {
		return watchBatch{}, err
	}
	var reqs []*sandrunv1.Request
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			rows.Close()
			return watchBatch{}, err
		}
		request := r.Proto()
		reqs = append(reqs, request)
		batch.rows = append(batch.rows, watchRow{seq: r.ChangeSeq, msg: &sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_Request{Request: request}}})
	}
	if err := rows.Err(); err != nil {
		return watchBatch{}, err
	}
	rows, err = tx.Query(ctx, "SELECT "+runnerColumns+" FROM runners WHERE organization_id = $1 AND "+cond, runArgs...)
	if err != nil {
		return watchBatch{}, err
	}
	batch.rows, err = pgx.AppendRows(batch.rows, rows, func(row pgx.CollectableRow) (watchRow, error) {
		r, err := scanRunner(row)
		if err != nil {
			return watchRow{}, err
		}
		return watchRow{seq: r.ChangeSeq, msg: &sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_Runner{Runner: r.Proto()}}}, nil
	})
	if err != nil {
		return watchBatch{}, err
	}

	if len(removable) > 0 {
		ids := make([]string, 0, len(removable))
		for id := range removable {
			ids = append(ids, id)
		}
		rows, err := tx.Query(ctx, `SELECT id::text FROM unnest($2::uuid[]) AS candidate(id)
			WHERE NOT EXISTS (SELECT 1 FROM runners WHERE organization_id = $1 AND runner_id = candidate.id)`, orgID, ids)
		if err != nil {
			return watchBatch{}, err
		}
		batch.removed, err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return watchBatch{}, err
		}
	}
	// Read the job details in the snapshot that supplied the requests: a
	// teardown that commits between two snapshots would otherwise look like a
	// successful lookup that found no details. A lookup error discards the
	// whole batch (the deferred rollback ends the transaction).
	if err := h.e.decorate(ctx, tx, orgID, reqs...); err != nil {
		return watchBatch{}, err
	}
	// End the transaction before the caller writes to the stream.
	if err := tx.Commit(ctx); err != nil {
		return watchBatch{}, err
	}
	slices.SortFunc(batch.rows, func(a, b watchRow) int { return cmp.Compare(a.seq, b.seq) })
	return batch, nil
}
