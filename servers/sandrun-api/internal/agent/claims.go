// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/integration"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// ClaimState is the state of a stored vendor claim.
type ClaimState int16

const (
	// ClaimHeld: SandRun holds the claim at the vendor.
	ClaimHeld ClaimState = 1
	// ClaimReleased: SandRun released the claim, or the vendor no longer
	// gives it to SandRun.
	ClaimReleased ClaimState = 2
)

// Claim is the vendor claim of one request.
type Claim struct {
	RequestID       string
	OrganizationID  string
	IntegrationID   string
	Vendor          sandrunv1.AgentVendor
	VendorRequestID string
	DemandMarker    string
	// WorkerID is the worker ID (Cursor) or acceptor ID (Devin) that SandRun
	// chose for the claim; the runner program uses the same value.
	WorkerID string
	// Scope is what the claim names: the Cursor pool name or the Devin
	// outpost ID.
	Scope string
	// Endpoint is a non-secret address that the runner program needs
	// (OpenAI Codex: the session's environment.remote_url); empty for the
	// other vendors.
	Endpoint string
	// WorkspaceDirectory is the guest directory that the session expects
	// (OpenAI Codex: environment.workspace_directory); empty otherwise.
	WorkspaceDirectory string
	State              ClaimState
	CreateTime         time.Time
	// OperatorMessageTime is when the vendor confirmed the operator message
	// of the claim; nil when SandRun sent none or the vendor did not confirm
	// it. A retried release uses it to skip a message that is already shown.
	OperatorMessageTime *time.Time
	// OperatorMessageUncertainTime is when SandRun sent the operator message
	// and could not tell whether the vendor delivered it (a timeout, a dropped
	// reply or an unresolved redirect); nil when SandRun made no such attempt.
	// A retried release skips the message when it is set, so an uncertain
	// delivery never becomes a second message. It stays separate from
	// OperatorMessageTime, which only a confirmed message sets.
	OperatorMessageUncertainTime *time.Time
}

const claimColumns = `c.request_id::text, c.organization_id::text, c.agent_integration_id::text, c.vendor, c.vendor_request_id, c.demand_marker,
	c.worker_id, c.scope, c.endpoint, c.workspace_directory, c.state, c.create_time, c.operator_message_time,
	c.operator_message_uncertain_time`

func scanClaim(row interface{ Scan(dest ...any) error }) (*Claim, error) {
	var c Claim
	var vendor, state int16
	dest := []any{&c.RequestID, &c.OrganizationID, &c.IntegrationID, &vendor, &c.VendorRequestID, &c.DemandMarker,
		&c.WorkerID, &c.Scope, &c.Endpoint, &c.WorkspaceDirectory, &state, &c.CreateTime, &c.OperatorMessageTime, &c.OperatorMessageUncertainTime}
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	c.Vendor, c.State = sandrunv1.AgentVendor(vendor), ClaimState(state)
	return &c, nil
}

var errNoClaim = errors.New("the request has no vendor claim")

// claim loads the claim of a request.
func (h *Hub) claim(ctx context.Context, q db.Querier, requestID string) (*Claim, error) {
	c, err := scanClaim(q.QueryRow(ctx, "SELECT "+claimColumns+" FROM agent_claims c WHERE c.request_id = $1", requestID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoClaim
	}
	return c, err
}

// Claim returns the claim of a request, for tests and vendor layers.
func (h *Hub) Claim(ctx context.Context, requestID string) (*Claim, error) {
	return h.claim(ctx, h.svc.DB.Pool, requestID)
}

func (h *Hub) setClaimState(ctx context.Context, q db.Querier, requestID string, from, to ClaimState) error {
	_, err := q.Exec(ctx, "UPDATE agent_claims SET state = $3, update_time = $4 WHERE request_id = $1 AND state = $2", requestID, int16(from), int16(to), h.svc.NowUTC())
	return err
}

// MarkOperatorMessageSent records that the vendor confirmed the operator
// message of a held claim, so that a retried release does not send it again.
// It keeps the first time and sets the field of cl.
func (h *Hub) MarkOperatorMessageSent(ctx context.Context, cl *Claim) error {
	now := h.svc.NowUTC()
	_, err := h.svc.DB.Pool.Exec(ctx, "UPDATE agent_claims SET operator_message_time = $2, update_time = $2 WHERE request_id = $1 AND state = $3 AND operator_message_time IS NULL",
		cl.RequestID, now, int16(ClaimHeld))
	if err == nil && cl.OperatorMessageTime == nil {
		cl.OperatorMessageTime = &now
	}
	return err
}

// MarkOperatorMessageUncertain records that SandRun sent the operator message
// of a held claim and cannot tell whether the vendor delivered it, so that a
// retried release does not send it again. It keeps the first time, never
// replaces a confirmed message, and sets the field of cl.
func (h *Hub) MarkOperatorMessageUncertain(ctx context.Context, cl *Claim) error {
	now := h.svc.NowUTC()
	_, err := h.svc.DB.Pool.Exec(ctx, `UPDATE agent_claims SET operator_message_uncertain_time = $2, update_time = $2
		WHERE request_id = $1 AND state = $3 AND operator_message_time IS NULL AND operator_message_uncertain_time IS NULL`,
		cl.RequestID, now, int16(ClaimHeld))
	if err == nil && cl.OperatorMessageUncertainTime == nil {
		cl.OperatorMessageUncertainTime = &now
	}
	return err
}

// heldClaim is a held claim with its request.
type heldClaim struct {
	claim *Claim
	req   *work.Request
}

type heldClaimLookupMode uint8

const (
	bestEffortClaimLookup heldClaimLookupMode = iota
	strictClaimLookup
)

// heldClaims returns the held claims of registered vendors whose request
// matches where (c is agent_claims, r is requests), with their requests.
// Strict lookup fails if any selected request cannot be loaded.
func (h *Hub) heldClaims(ctx context.Context, mode heldClaimLookupMode, where string, args ...any) ([]heldClaim, error) {
	vendors := make([]int16, 0, len(h.vendors))
	for v := range h.vendors {
		vendors = append(vendors, int16(v))
	}
	args = append(args, vendors)
	rows, err := h.svc.DB.Pool.Query(ctx, "SELECT "+claimColumns+" FROM agent_claims c JOIN requests r ON r.request_id = c.request_id WHERE c.state = 1 AND c.vendor = ANY($"+
		strconv.Itoa(len(args))+") AND "+where+" ORDER BY c.create_time", args...)
	if err != nil {
		return nil, err
	}
	claims, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Claim, error) {
		return scanClaim(row)
	})
	if err != nil {
		return nil, err
	}
	out := make([]heldClaim, 0, len(claims))
	for _, c := range claims {
		req, err := h.engine.GetRequest(ctx, h.svc.DB.Pool, c.OrganizationID, c.RequestID)
		if err != nil {
			if mode == strictClaimLookup {
				return nil, fmt.Errorf("load request %s for held vendor claim: %w", c.RequestID, err)
			}
			continue
		}
		out = append(out, heldClaim{claim: c, req: req})
	}
	return out, nil
}

// Demand is one pending vendor request that a watch saw.
type Demand struct {
	// VendorRequestID is the Cursor request ID or the Devin session ID.
	VendorRequestID string
	// Marker identifies this pending entry of the vendor request (Cursor
	// createdAtMs, Devin metadata.created_at).
	Marker string
	// Scope is what the claim names (Cursor pool name, Devin outpost ID).
	Scope string
	// Claim claims the vendor request for workerID with the integration
	// that owns the claim. It returns ErrClaimTaken on a vendor conflict.
	Claim func(ctx context.Context, in integration.Integration, workerID string) error
}

// ErrClaimTaken reports that another worker holds a vendor request; it is
// normal operation, not a failure.
var ErrClaimTaken = errors.New("another worker holds the vendor request")

// latestVendorClaim returns the newest claim of a vendor request, or nil.
func (h *Hub) latestVendorClaim(ctx context.Context, q db.Querier, orgID string, vendor sandrunv1.AgentVendor, vendorRequestID string) (*Claim, error) {
	c, err := scanClaim(q.QueryRow(ctx, `SELECT `+claimColumns+` FROM agent_claims c WHERE c.organization_id = $1 AND c.vendor = $2 AND c.vendor_request_id = $3
		ORDER BY c.create_time DESC, c.request_id DESC LIMIT 1`, orgID, int16(vendor), vendorRequestID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

// latestClaim returns the newest claim of a vendor request with its request.
func (h *Hub) latestClaim(ctx context.Context, q db.Querier, orgID string, vendor sandrunv1.AgentVendor, vendorRequestID string) (*Claim, *work.Request, error) {
	c, err := h.latestVendorClaim(ctx, q, orgID, vendor, vendorRequestID)
	if err != nil || c == nil {
		return nil, nil, err
	}
	req, err := h.engine.GetRequest(ctx, q, orgID, c.RequestID)
	if err != nil {
		return nil, nil, err
	}
	return c, req, nil
}

// openClaim returns a claim of a vendor request whose request is open
// (not terminal) with that request, or nil. It does not rely on the claim
// creation times: after a backwards clock step the claim of an open request
// can sort behind the claim of an ended one, so the newest claim alone does
// not show whether the vendor request has an open request. The newest open
// claim wins when more than one is open.
func (h *Hub) openClaim(ctx context.Context, q db.Querier, orgID string, vendor sandrunv1.AgentVendor, vendorRequestID string) (*Claim, *work.Request, error) {
	c, err := scanClaim(q.QueryRow(ctx, `SELECT `+claimColumns+` FROM agent_claims c JOIN requests r ON r.request_id = c.request_id
		WHERE c.organization_id = $1 AND c.vendor = $2 AND c.vendor_request_id = $3 AND r.state = ANY($4)
		ORDER BY c.create_time DESC, c.request_id DESC LIMIT 1`, orgID, int16(vendor), vendorRequestID, work.OpenRequestStates()))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	req, err := h.engine.GetRequest(ctx, q, orgID, c.RequestID)
	if err != nil {
		return nil, nil, err
	}
	return c, req, nil
}

// currentClaim returns the claim that watched handling acts on, with its
// request: the claim of the open request of a vendor request, and without an
// open request the newest claim. It returns nil when the vendor request has no
// claim.
func (h *Hub) currentClaim(ctx context.Context, q db.Querier, orgID string, vendor sandrunv1.AgentVendor, vendorRequestID string) (*Claim, *work.Request, error) {
	c, req, err := h.openClaim(ctx, q, orgID, vendor, vendorRequestID)
	if err != nil || c != nil {
		return c, req, err
	}
	return h.latestClaim(ctx, q, orgID, vendor, vendorRequestID)
}

// demandDeclined reports whether a user canceled any request of this pending
// entry (the same demand marker) before it started. It does not rely on the
// claim creation times: after a backwards clock step the claim of the canceled
// request can sort behind the claim of an earlier ended request. A declined
// entry gets no later claim, so any such request is the latest decision.
func (h *Hub) demandDeclined(ctx context.Context, q db.Querier, orgID string, vendor sandrunv1.AgentVendor, vendorRequestID, marker string) (bool, error) {
	var declined bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_claims c JOIN requests r ON r.request_id = c.request_id
		WHERE c.organization_id = $1 AND c.vendor = $2 AND c.vendor_request_id = $3 AND c.demand_marker = $4
		AND r.start_time IS NULL AND r.end_reason = $5)`, orgID, int16(vendor), vendorRequestID, marker,
		int16(sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER)).Scan(&declined)
	return declined, err
}

// nextSourceKey returns the source key of a new request of a vendor
// request: the vendor request ID when no request of the source has it, and
// otherwise `<vendor request ID>#<n>` with n one more than the highest
// suffix of the stored requests (the first request counts as 1). The
// retention job deletes old ended requests with their claims, so a count of
// the stored claims could select a key that a newer request still has.
func (h *Hub) nextSourceKey(ctx context.Context, q db.Querier, orgID string, source work.Source, vendorRequestID string) (string, error) {
	rows, err := q.Query(ctx, `SELECT source_key FROM requests WHERE organization_id = $1 AND source = $2
		AND (source_key = $3 OR left(source_key, length($3) + 1) = $3 || '#')`, orgID, int16(source), vendorRequestID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	high := 0
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return "", err
		}
		if key == vendorRequestID {
			high = max(high, 1)
		} else if n, err := strconv.Atoi(key[len(vendorRequestID)+1:]); err == nil && n > 0 {
			high = max(high, n)
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if high == 0 {
		return vendorRequestID, nil
	}
	return vendorRequestID + "#" + strconv.Itoa(high+1), nil
}

// demandProfileID selects the oldest AGENT_SESSION runner profile of the
// integration whose guest OS the rules support (a saved profile that fails
// the rules, such as a WINDOWS one, never routes work). The other profiles
// can still keep warm runners.
func demandProfileID(ctx context.Context, q db.Querier, in integration.Integration, rules profile.Rules) (string, error) {
	unsupported := make([]int16, 0, 1)
	for _, g := range rules.UnsupportedGuestOSes() {
		unsupported = append(unsupported, int16(g))
	}
	var id string
	err := q.QueryRow(ctx, `SELECT runner_profile_id::text FROM runner_profiles WHERE organization_id = $1 AND agent_integration_id = $2 AND workload_kind = $3
		AND NOT (guest_os = ANY($4)) ORDER BY create_time, runner_profile_id LIMIT 1`, in.OrganizationID, in.ID, int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION), unsupported).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// lockDemandProfile locks the organization, the required link, then
// the profile. It checks that the selected profile still serves the integration.
func (h *Hub) lockDemandProfile(ctx context.Context, tx pgx.Tx, in integration.Integration, id, requiredLinkID string) (*profile.Profile, error) {
	if err := api.LockOrganizationShare(ctx, tx, in.OrganizationID); err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return nil, ErrNoProfile
		}
		return nil, err
	}
	if requiredLinkID == "" {
		return nil, ErrNoActiveLink
	}
	ok, err := h.engine.Links().LockDispatchable(ctx, tx, in.OrganizationID, requiredLinkID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNoActiveLink
	}
	if err := profile.LockShare(ctx, tx, in.OrganizationID, id); err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return nil, ErrNoProfile
		}
		return nil, err
	}
	p, err := h.engine.Profiles().Get(ctx, tx, in.OrganizationID, id)
	if err != nil {
		return nil, err
	}
	if p.Kind != sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION || p.AgentIntegrationID != in.ID || !h.engine.Profiles().Eligible(p) {
		return nil, ErrNoProfile
	}
	return p, nil
}

// admit claims a pending vendor request and creates its SandRun request:
//
//   - When an open request of the vendor request exists and is QUEUED or
//     STARTING, the vendor shows the entry as pending again: either a
//     repeated event, or SandRun's claim lapsed (for example, at a Devin claim
//     deadline). SandRun claims it again with the same worker ID; a conflict
//     changes nothing, because the claim can still be SandRun's.
//   - When the newest request of the vendor request ended and SandRun still
//     holds its claim, SandRun releases that claim first; while the vendor
//     does not confirm the release, SandRun claims nothing.
//   - When a user canceled a request of the same pending entry (same marker)
//     in SandRun before it started, the entry is not claimed again (see
//     demandDeclined).
//   - Otherwise SandRun claims it with a new worker ID and creates a request
//     with the oldest profile that names the integration. The source key is
//     the vendor request ID, with `#<n>` for a later request of the same
//     vendor request (a Cursor follow-up or a Devin resume reuses the ID);
//     see nextSourceKey.
func (h *Hub) admit(ctx, leaseContext context.Context, v Vendor, in integration.Integration, linkID string, d Demand) error {
	logAttrs := []slog.Attr{slog.String("organization_id", in.OrganizationID), slog.String("agent_integration_id", in.ID),
		slog.String("vendor", VendorLabel(in.Vendor)), slog.String("vendor_request_id", d.VendorRequestID)}
	vendorKey := vendorRequestKey{in.OrganizationID, in.Vendor, d.VendorRequestID}
	unlock, err := h.lockVendorRequest(ctx, vendorKey)
	if err != nil {
		return err
	}
	defer unlock()
	switch h.reconcileAdmissionWithin(ctx, vendorKey) {
	case admissionUnresolved, admissionReleasePending:
		return nil
	}
	c, req, err := h.currentClaim(ctx, h.svc.DB.Pool, in.OrganizationID, in.Vendor, d.VendorRequestID)
	if err != nil {
		return err
	}
	if c != nil && !work.RequestTerminal(req.State) {
		if req.State == sandrunv1.RequestState_REQUEST_STATE_RUNNING {
			return nil
		}
		// Several watchers can see the same vendor demand. Use the
		// original integration so recovery and release use its credential.
		if c.IntegrationID != in.ID {
			in, err = h.integrations.Get(ctx, h.svc.DB.Pool, c.OrganizationID, c.IntegrationID)
			if err != nil {
				return err
			}
		}
		p := pendingAdmission{claim: c, integration: in, linkID: linkID, renewal: true}
		claimed, err := h.callAdmission(ctx, p, d.Claim)
		if claimed {
			h.log.LogAttrs(ctx, slog.LevelInfo, "agent_claim_renewed", append(logAttrs, slog.String("request_id", c.RequestID))...)
		}
		return err
	}
	if c != nil && c.State == ClaimHeld {
		// The earlier request ended, but SandRun did not release its claim
		// yet. Release it before the new claim, because a later release
		// would end the new claim (see lockVendorRequest).
		done, err := h.releaseClaimLocked(ctx, c, req)
		if err != nil {
			return fmt.Errorf("release the earlier claim: %w", err)
		}
		if !done {
			// The next list or event admits the entry.
			h.log.LogAttrs(ctx, slog.LevelInfo, "agent_demand_deferred", append(logAttrs, slog.String("request_id", c.RequestID), slog.String("cause", "earlier_claim_held"))...)
			return nil
		}
	}
	declined, err := h.demandDeclined(ctx, h.svc.DB.Pool, in.OrganizationID, in.Vendor, d.VendorRequestID, d.Marker)
	if err != nil {
		return fmt.Errorf("read the declined demand: %w", err)
	}
	if declined {
		h.log.LogAttrs(ctx, slog.LevelDebug, "agent_demand_ignored", append(logAttrs, slog.String("cause", "declined"))...)
		return nil
	}
	profileID, err := demandProfileID(ctx, h.svc.DB.Pool, in, h.engine.Profiles().Rules())
	if err != nil {
		return err
	}
	if profileID == "" {
		h.log.LogAttrs(ctx, slog.LevelDebug, "agent_demand_ignored", append(logAttrs, slog.String("cause", "no_profile"))...)
		return nil
	}
	requestID := api.NewID()
	claim := &Claim{RequestID: requestID, OrganizationID: in.OrganizationID, IntegrationID: in.ID, Vendor: in.Vendor, VendorRequestID: d.VendorRequestID,
		DemandMarker: d.Marker, WorkerID: "sandrun-" + requestID, Scope: d.Scope, State: ClaimHeld}
	admission := pendingAdmission{claim: claim, integration: in, profileID: profileID, linkID: linkID, lease: leaseContext}
	claimed, err := h.callAdmission(ctx, admission, d.Claim)
	if err != nil || !claimed {
		return err
	}
	var transactionID string
	err = h.inTx(ctx, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, "SELECT request_id::text FROM pending_agent_claims WHERE request_id = $1 AND phase = $2 FOR UPDATE",
			requestID, admissionAccepted).Scan(&id); err != nil {
			return err
		}
		var err error
		transactionID, err = h.storeAdmission(ctx, tx, v, admission)
		return err
	})
	if transactionID != "" && err == nil {
		h.admissionCommitted(ctx, admission)
		return nil
	}
	if !errors.Is(err, pgx.ErrTxCommitRollback) {
		admission.transactionID = transactionID
	}
	h.recordPendingAdmission(vendorKey, admission)
	switch h.reconcileAdmissionWithin(ctx, vendorKey) {
	case admissionCommitted:
		return nil
	case admissionUnresolved:
		h.log.LogAttrs(ctx, slog.LevelWarn, "agent_admission_outcome_unknown", append(logAttrs, slog.String("request_id", requestID))...)
	}
	if err != nil {
		return fmt.Errorf("store request: %w", err)
	}
	return nil
}

// storeAdmission replaces the locked pending row with its request and claim.
func (h *Hub) storeAdmission(ctx context.Context, tx pgx.Tx, v Vendor, p pendingAdmission) (string, error) {
	c := p.claim
	var active bool
	if err := tx.QueryRow(ctx, "SELECT deletion_attempt_id IS NULL FROM organizations WHERE organization_id = $1 FOR KEY SHARE",
		c.OrganizationID).Scan(&active); err != nil || !active {
		return "", err
	}
	prof, err := h.lockDemandProfile(ctx, tx, p.integration, p.profileID, p.linkID)
	if errors.Is(err, ErrNoProfile) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	key, err := h.nextSourceKey(ctx, tx, c.OrganizationID, v.Source(), c.VendorRequestID)
	if err != nil {
		return "", err
	}
	r, ok, err := h.engine.CreateRequest(ctx, tx, work.NewRequest{Profile: prof, Source: v.Source(), SourceKey: key, RequestID: c.RequestID})
	if err != nil || !ok {
		return "", err
	}
	now := h.svc.NowUTC()
	var xid string
	if err := tx.QueryRow(ctx, `INSERT INTO agent_claims (request_id, organization_id, agent_integration_id, vendor, vendor_request_id, demand_marker,
		worker_id, scope, state, create_time, update_time) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10)
		RETURNING pg_current_xact_id()::text`, r.ID, c.OrganizationID, c.IntegrationID, int16(c.Vendor), c.VendorRequestID,
		c.DemandMarker, c.WorkerID, c.Scope, int16(ClaimHeld), now).Scan(&xid); err != nil {
		return "", err
	}
	if err := deletePendingAdmission(ctx, tx, c.RequestID); err != nil {
		return "", err
	}
	return xid, nil
}

// callAdmission records that the vendor may receive the call before issuing
// it. The row lock orders the call and its acknowledgement with recovery
// on another replica. A canceled or failed call leaves the marker to probe.
func (h *Hub) callAdmission(ctx context.Context, p pendingAdmission, claim func(context.Context, integration.Integration, string) error) (bool, error) {
	reserved, err := h.reserveAdmission(ctx, p)
	if err != nil || !reserved {
		return false, err
	}
	tag, err := h.svc.DB.Pool.Exec(ctx, "UPDATE pending_agent_claims SET phase = $2 WHERE request_id = $1 AND phase = $3",
		p.claim.RequestID, admissionCalling, admissionReserved)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	var claimed bool
	err = h.inTx(ctx, func(tx pgx.Tx) error {
		var phase admissionPhase
		err := tx.QueryRow(ctx, "SELECT phase FROM pending_agent_claims WHERE request_id = $1 FOR UPDATE",
			p.claim.RequestID).Scan(&phase)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && phase != admissionCalling) {
			return nil
		}
		if err != nil {
			return err
		}
		if p.renewal {
			// Order the renewal with an end of its request on any replica.
			// The admit check read the request without a lock. Holding the
			// share lock until this transaction commits makes a concurrent
			// end (a cancellation, for example) wait, so its claim release
			// runs after the renewal settles and releases the renewed claim.
			// A request that ended first stops the renewal before the vendor
			// call, and the marker is cleared because no call was made.
			cur, err := h.engine.LockRequestShare(ctx, tx, p.claim.RequestID)
			if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
				return err
			}
			if err != nil || work.RequestTerminal(cur.State) {
				return deletePendingAdmission(ctx, tx, p.claim.RequestID)
			}
		}
		// The transaction holds a pool connection and the marker row lock. A
		// renewal can use another integration than the watcher, whose Claim
		// then reads that integration's credential. Read it through this
		// transaction: a second pool connection waits forever when the pool
		// has one connection (pool_max_conns=1).
		if err := claim(integration.WithQuerier(ctx, tx), p.integration, p.claim.WorkerID); err != nil {
			if errors.Is(err, ErrClaimTaken) {
				// A conflict can be the provider's response to an earlier
				// accepted call. Recovery checks the exact worker identity.
				return nil
			}
			return err
		}
		claimed = true
		if p.renewal {
			return h.settleRenewal(ctx, tx, p.claim)
		}
		_, err = tx.Exec(ctx, "UPDATE pending_agent_claims SET phase = $2 WHERE request_id = $1", p.claim.RequestID, admissionAccepted)
		return err
	})
	return claimed && err == nil, err
}

func (h *Hub) settleRenewal(ctx context.Context, tx pgx.Tx, c *Claim) error {
	if err := h.setClaimState(ctx, tx, c.RequestID, ClaimReleased, ClaimHeld); err != nil {
		return err
	}
	return deletePendingAdmission(ctx, tx, c.RequestID)
}

func deletePendingAdmission(ctx context.Context, q db.Querier, requestID string) error {
	_, err := q.Exec(ctx, "DELETE FROM pending_agent_claims WHERE request_id = $1", requestID)
	return err
}

// reserveAdmission commits a marker before any vendor call. It takes the
// organization, link and integration locks in that order. The link check
// prevents a stale watcher from claiming demand again after release.
// Organization deletion intent prevents new admissions during preparation.
func (h *Hub) reserveAdmission(ctx context.Context, p pendingAdmission) (bool, error) {
	c := p.claim
	var reserved bool
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		if err := api.LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
			if connect.CodeOf(err) == connect.CodeNotFound {
				return nil
			}
			return err
		}
		ok, err := h.engine.Links().LockDispatchable(ctx, tx, c.OrganizationID, p.linkID)
		if err != nil || !ok {
			return err
		}
		var integrationExists int
		err = tx.QueryRow(ctx, `SELECT 1 FROM agent_integrations i
			JOIN organizations o ON o.organization_id = i.organization_id
			WHERE i.agent_integration_id = $1 AND i.organization_id = $2
			AND o.deletion_attempt_id IS NULL FOR KEY SHARE OF i`, c.IntegrationID, c.OrganizationID).Scan(&integrationExists)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO pending_agent_claims (request_id, organization_id, agent_integration_id, vendor, vendor_request_id,
			phase, renewal, demand_marker, scope, runner_profile_id, ownsand_link_id, worker_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, '')::uuid, $11, $12)
			ON CONFLICT (organization_id, vendor, vendor_request_id) DO NOTHING`,
			c.RequestID, c.OrganizationID, c.IntegrationID, int16(c.Vendor), c.VendorRequestID,
			admissionReserved, p.renewal, c.DemandMarker, c.Scope, p.profileID, p.linkID, c.WorkerID)
		reserved = tag.RowsAffected() == 1
		return err
	})
	return reserved, err
}

// releasePendingAdmission orders release with a later lease's recovery.
func (h *Hub) releasePendingAdmission(ctx context.Context, p *pendingAdmission) (bool, error) {
	var done bool
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(ctx, "SELECT request_id::text FROM pending_agent_claims WHERE request_id = $1 FOR UPDATE",
			p.claim.RequestID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			done = true
			return nil
		}
		if err != nil {
			return err
		}
		if !p.settled {
			p.settled = h.releaseAfterObservation(integration.WithQuerier(ctx, tx), p)
		}
		if !p.settled {
			return nil
		}
		done = true
		return deletePendingAdmission(ctx, tx, id)
	})
	return done, err
}

func (h *Hub) recordPendingAdmission(key vendorRequestKey, p pendingAdmission) {
	h.claimLocksMu.Lock()
	h.pendingAdmissions[key] = p
	h.claimLocksMu.Unlock()
}

type pendingAdmission struct {
	claim       *Claim
	integration integration.Integration
	profileID   string
	linkID      string
	lease       context.Context
	renewal     bool
	// An empty transactionID means no request committed and only release remains.
	transactionID string
	// settled means only the durable marker needs to be cleared.
	settled bool
	// releaseAttempted means a release call ended without a confirmed result.
	// It may have taken effect, and the vendor may have assigned the entry to
	// another worker since, so a retry first checks the exact worker identity.
	releaseAttempted bool
}

type admissionOutcome string

const (
	admissionUnresolved admissionOutcome = "in progress"
	admissionCommitted  admissionOutcome = "committed"
	admissionAborted    admissionOutcome = "aborted"
	// admissionExpired means PostgreSQL no longer retains the transaction
	// status and no claim row is visible. The local entry is dropped without a
	// release; recoverAdmission settles the durable pending row.
	admissionExpired        admissionOutcome = "expired"
	admissionReleasePending admissionOutcome = "release pending"
	admissionAbsent         admissionOutcome = ""
)

const admissionProbeTimeout = 2 * time.Second

func (h *Hub) admissionCommitted(ctx context.Context, p pendingAdmission) {
	h.log.InfoContext(ctx, "agent_request_claimed", slog.String("organization_id", p.claim.OrganizationID),
		slog.String("agent_integration_id", p.claim.IntegrationID), slog.String("vendor", VendorLabel(p.claim.Vendor)),
		slog.String("vendor_request_id", p.claim.VendorRequestID), slog.String("request_id", p.claim.RequestID),
		slog.String("runner_profile_id", p.profileID))
	h.svc.WorkChanged(p.claim.OrganizationID)
}

// releaseAfterObservation releases the claim, and after an unconfirmed
// release it first observes the exact worker identity. The vendor releases by
// request ID alone, so a repeated release must not reach a later assignment
// of the entry. A not-ours or unknown observation never releases: the first
// settles the marker and the second keeps it for the next retry.
func (h *Hub) releaseAfterObservation(ctx context.Context, p *pendingAdmission) bool {
	if p.releaseAttempted {
		observer, ok := h.vendors[p.claim.Vendor].(AdmissionObserver)
		if !ok {
			return false
		}
		owner, err := observer.ObserveAdmission(ctx, p.integration, p.claim)
		if err != nil {
			h.log.WarnContext(ctx, "agent_claim_release_observation_failed", slog.String("organization_id", p.claim.OrganizationID),
				slog.String("request_id", p.claim.RequestID), slog.Any("error", err))
			return false
		}
		switch owner {
		case AdmissionNotOurs:
			return true
		case AdmissionUnknown:
			return false
		}
	}
	done := h.releaseUnusedClaim(ctx, *p)
	p.releaseAttempted = !done
	return done
}

func (h *Hub) releaseUnusedClaim(ctx context.Context, p pendingAdmission) bool {
	req := &work.Request{ID: p.claim.RequestID, OrganizationID: p.claim.OrganizationID, State: sandrunv1.RequestState_REQUEST_STATE_CANCELED,
		EndReason: sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE}
	done, err := h.vendors[p.claim.Vendor].Release(ctx, p.integration, p.claim, req)
	if err != nil {
		h.log.WarnContext(ctx, "agent_claim_release_failed", slog.String("organization_id", p.claim.OrganizationID),
			slog.String("request_id", p.claim.RequestID), slog.Any("error", err))
	}
	return done
}

func (h *Hub) reconcileAdmissions(ctx context.Context) {
	h.claimLocksMu.Lock()
	keys := slices.Collect(maps.Keys(h.pendingAdmissions))
	h.claimLocksMu.Unlock()
	for _, key := range keys {
		unlock, err := h.lockVendorRequest(ctx, key)
		if err != nil {
			return
		}
		h.reconcileAdmission(key)
		unlock()
	}
	h.recoverAdmissions(ctx)
}

// reconcileAdmission runs under the vendor request lock. The poller retries
// unresolved outcomes and incomplete releases even without vendor events.
func (h *Hub) reconcileAdmission(key vendorRequestKey) admissionOutcome {
	return h.reconcileAdmissionWithin(context.Background(), key)
}

// reconcileAdmissionWithin reconciles like reconcileAdmission and also stops
// when bound ends. The inline call in admit passes its stream context, so a
// slow probe or vendor release cannot hold the watch callback past the
// stream's rotation. The wait for the callback delays the next list. An
// outcome that the bound cut short stays in the pending entry, and the
// poller settles it later under the lease alone.
func (h *Hub) reconcileAdmissionWithin(bound context.Context, key vendorRequestKey) admissionOutcome {
	h.claimLocksMu.Lock()
	p, found := h.pendingAdmissions[key]
	h.claimLocksMu.Unlock()
	if !found {
		return admissionAbsent
	}
	outcome := admissionAbsent
	// This path knows the original call succeeded. After lease loss,
	// keep the durable marker for recovery with a fresh vendor lookup.
	if p.lease.Err() == nil {
		ctx, stop := boundedLease(p.lease, bound)
		defer stop()
		outcome = admissionAborted
		if p.transactionID != "" {
			outcome = h.probeAdmission(ctx, p)
		}
		switch outcome {
		case admissionUnresolved:
			return outcome
		case admissionCommitted:
			h.admissionCommitted(ctx, p)
		case admissionExpired:
			// A missing claim never proves rollback, so nothing is released
			// here. Dropping the local entry lets recoverAdmission handle the
			// durable pending row under its lease and worker-binding checks.
			h.log.WarnContext(ctx, "agent_admission_status_expired", slog.String("organization_id", p.claim.OrganizationID),
				slog.String("vendor", VendorLabel(p.claim.Vendor)), slog.String("request_id", p.claim.RequestID))
		case admissionAborted:
			p.transactionID = ""
			done, err := h.releasePendingAdmission(ctx, &p)
			if err != nil {
				h.log.WarnContext(ctx, "agent_pending_claim_cleanup_failed", slog.String("request_id", p.claim.RequestID), slog.Any("error", err))
			}
			if err != nil || !done {
				h.recordPendingAdmission(key, p)
				return admissionReleasePending
			}
		}
	}
	h.claimLocksMu.Lock()
	delete(h.pendingAdmissions, key)
	h.claimLocksMu.Unlock()
	return outcome
}

// boundedLease returns a context that ends with lease or bound, whichever
// ends first, and keeps the values of lease.
func boundedLease(lease, bound context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(lease)
	stopAfter := context.AfterFunc(bound, cancel)
	// AfterFunc runs cancel in its own goroutine, also when bound already
	// ended. Cancel here so that no database or vendor call starts then.
	if bound.Err() != nil {
		cancel()
	}
	return ctx, func() {
		stopAfter()
		cancel()
	}
}

func (h *Hub) probeAdmission(ctx context.Context, p pendingAdmission) admissionOutcome {
	probeCtx, cancel := context.WithTimeout(ctx, admissionProbeTimeout)
	defer cancel()
	var status *string
	// A visible claim proves that the request and claim committed together.
	// A missing row can precede a late commit. Only PostgreSQL's transaction
	// status can prove rollback. A NULL status means that evidence expired,
	// which differs from a failed lookup or an in-progress transaction.
	err := h.svc.DB.Pool.QueryRow(probeCtx, `SELECT CASE WHEN EXISTS (
		SELECT 1 FROM agent_claims WHERE request_id = $1
	) THEN 'committed' ELSE pg_xact_status($2::text::xid8) END`, p.claim.RequestID, p.transactionID).Scan(&status)
	if err != nil {
		return admissionUnresolved
	}
	if status == nil {
		return admissionExpired
	}
	switch admissionOutcome(*status) {
	case admissionCommitted:
		return admissionCommitted
	case admissionAborted:
		return admissionAborted
	default:
		return admissionUnresolved
	}
}

// ClaimOwnership is the vendor's current ownership of a queued claim.
type ClaimOwnership uint8

const (
	// ClaimOwnershipUnknown includes pending entries that can be reclaimed.
	ClaimOwnershipUnknown ClaimOwnership = iota
	ClaimOwnershipHeld
	ClaimOwnershipLost
)

// checkQueuedClaim uses the same lock and transaction as a delivered loss.
// A queued claim is ready for dispatch only after the vendor confirms it.
func (h *Hub) checkQueuedClaim(ctx context.Context, c *Claim, check func(context.Context, *Claim) (ClaimOwnership, error)) (bool, error) {
	var ownership ClaimOwnership
	err := h.lost(ctx, c, func(ctx context.Context) (bool, error) {
		var err error
		ownership, err = check(ctx, c)
		return ownership == ClaimOwnershipLost, err
	}, true)
	return ownership == ClaimOwnershipHeld && err == nil, err
}

// lost settles the observed claim after the vendor confirms loss. Only a
// request still queued under the dispatch lock ends with CANCELED_BY_SOURCE.
func (h *Hub) lost(ctx context.Context, observed *Claim, confirm func(context.Context) (bool, error), queuedOnly bool) error {
	orgID, vendor, vendorRequestID := observed.OrganizationID, observed.Vendor, observed.VendorRequestID
	unlock, err := h.lockVendorRequest(ctx, vendorRequestKey{orgID, vendor, vendorRequestID})
	if err != nil {
		return err
	}
	defer unlock()

	// Serialize confirmation with admission, which can reclaim the same
	// request with the same worker ID.
	confirmed, err := confirm(ctx)
	if err != nil || !confirmed {
		return err
	}

	var canceled *work.Request
	err = h.inTx(ctx, func(tx pgx.Tx) error {
		c, _, err := h.currentClaim(ctx, tx, orgID, vendor, vendorRequestID)
		if err != nil || c == nil || c.RequestID != observed.RequestID || c.State != ClaimHeld {
			return err
		}
		req, err := h.engine.LockRequest(ctx, tx, c.RequestID)
		if connect.CodeOf(err) == connect.CodeNotFound {
			// Retention can remove the request and claim after the lookup.
			return nil
		}
		if err != nil {
			return err
		}
		if queuedOnly && req.State != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
			return nil
		}
		if err := h.setClaimState(ctx, tx, req.ID, ClaimHeld, ClaimReleased); err != nil {
			return err
		}
		if req.State != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
			return nil
		}
		canceled, err = h.engine.EndRequestTx(ctx, tx, req.ID, work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_CANCELED,
			Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE})
		return err
	})
	if err == nil && canceled != nil {
		h.engine.Kick(orgID)
	}
	return err
}
