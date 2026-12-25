// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/integration"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// Optional Vendor interfaces.
//
// Pusher marks a vendor that pushes its demand to SandRun (an OpenAI webhook)
// instead of being watched: the Hub runs no watcher for its integrations.
//
// Restarter is a vendor whose watch is a child process (the Claude Code
// orchestrator): after the watch ended with an error, the Hub calls
// Restarted instead of counting sandrun_vendor_watch_reconnects_total and
// logging vendor_watch_reconnect, so the vendor counts and logs its own
// restart.
//
// SandboxEnder maps an unexpected sandbox end of the vendor's runners
// differently from the default (the runner FAILED, the request FAILED with
// RUNNER_LOST); ok=false keeps the default.
type (
	Pusher interface {
		PushesDemand()
	}
	Restarter interface {
		Restarted(ctx context.Context, log *slog.Logger, backoff time.Duration, err error)
	}
	SandboxEnder interface {
		SandboxEnded(req *work.Request, reason ownsandv1.SandboxEndReason) (out work.SandboxOutcome, ok bool)
	}
)

// ErrNoProfile reports that no AGENT_SESSION runner profile names the
// integration, so SandRun cannot queue its demand.
var ErrNoProfile = errors.New("no runner profile names the agent integration")

// ErrNoActiveLink reports that the required OwnSand link cannot dispatch.
var ErrNoActiveLink = errors.New("no active OwnSand link")

// DirectDemand is demand that a vendor pushed to sandrun: a Claude Code spawn
// request or an OpenAI environment connection. SandRun claims nothing at the
// vendor; the claim row only records the vendor identity of the request,
// so the shared adapter, the poller and the release path work as for the
// claimed vendors.
type DirectDemand struct {
	// VendorRequestID identifies the demand at the vendor (Claude Code
	// order ID, OpenAI session ID).
	VendorRequestID string
	// Scope, Endpoint and WorkspaceDirectory are stored with the claim
	// (Claude Code: the session ID; OpenAI: the environment ID, the remote
	// URL and the workspace directory).
	Scope, Endpoint, WorkspaceDirectory string
	// Marker is the demand marker of the claim row.
	Marker string
	// SourceKey is the request key; empty selects VendorRequestID.
	SourceKey string
	// Repeat: when no request of the vendor request is open, a new
	// request is created with `#<n>` appended to the source key. Without
	// Repeat, any earlier request of the vendor request makes the demand a
	// duplicate.
	Repeat bool
	// RequiredLinkID is the OwnSand link that must remain dispatchable
	// through the creation of new demand.
	RequiredLinkID string
	// QueueTime is when the vendor demand reached SandRun, when that is
	// earlier than the creation of the request (zero: the creation). It is
	// the queue time of the request, and MaxQueueWait runs from it.
	QueueTime time.Time
	// MaxQueueWait caps the queue wait from QueueTime (zero: no cap). The
	// profile's maximum queue wait still runs from the creation.
	MaxQueueWait time.Duration
	// CheckAdmission runs under the demand lock before reading or creating a claim.
	CheckAdmission func(ctx context.Context, tx pgx.Tx) error
	// Store runs in the transaction right after the request was created,
	// for example to store the encrypted Claude Code work order.
	Store func(ctx context.Context, tx pgx.Tx, req *work.Request) error
}

// CreateDirectTx creates the request of pushed demand and its claim row in
// the caller's transaction. It returns the request and created=false when
// an open request of the vendor request exists (any claim of it, whatever
// its creation time), or, without Repeat, when
// any request of it exists: a repeated delivery never creates a second
// request. It fails with ErrNoProfile when no profile names the
// integration, or with ErrNoActiveLink when the required link cannot
// dispatch. The caller calls Service.WorkChanged after the commit.
func (h *Hub) CreateDirectTx(ctx context.Context, tx pgx.Tx, v Vendor, in integration.Integration, d DirectDemand) (*work.Request, bool, error) {
	if err := LockDirectDemand(ctx, tx, in, d.VendorRequestID); err != nil {
		return nil, false, err
	}
	if d.CheckAdmission != nil {
		if err := d.CheckAdmission(ctx, tx); err != nil {
			return nil, false, err
		}
	}
	// With Repeat only an open request makes the demand a duplicate, and it
	// can be any claim of the vendor request: the newest claim by creation
	// time is not always the open one after a backwards clock step.
	find := h.latestClaim
	if d.Repeat {
		find = h.openClaim
	}
	c, req, err := find(ctx, tx, in.OrganizationID, in.Vendor, d.VendorRequestID)
	if err != nil {
		return nil, false, err
	}
	if c != nil {
		return req, false, nil
	}
	profileID, err := demandProfileID(ctx, tx, in, h.engine.Profiles().Rules())
	if err != nil {
		return nil, false, err
	}
	if profileID == "" {
		return nil, false, ErrNoProfile
	}
	p, err := h.lockDemandProfile(ctx, tx, in, profileID, d.RequiredLinkID)
	if err != nil {
		return nil, false, err
	}
	base := d.SourceKey
	if base == "" {
		base = d.VendorRequestID
	}
	key, err := h.nextSourceKey(ctx, tx, in.OrganizationID, v.Source(), base)
	if err != nil {
		return nil, false, err
	}
	requestID := api.NewID()
	r, created, err := h.engine.CreateRequest(ctx, tx, work.NewRequest{Profile: p, Source: v.Source(), SourceKey: key, RequestID: requestID, QueueTime: d.QueueTime, MaxQueueWait: d.MaxQueueWait})
	if err != nil || !created {
		return r, false, err
	}
	now := h.svc.NowUTC()
	if _, err := tx.Exec(ctx, `INSERT INTO agent_claims (request_id, organization_id, agent_integration_id, vendor, vendor_request_id, demand_marker,
		worker_id, scope, endpoint, workspace_directory, state, create_time, update_time) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $12)`,
		r.ID, in.OrganizationID, in.ID, int16(in.Vendor), d.VendorRequestID, d.Marker, "sandrun-"+r.ID, d.Scope, d.Endpoint, d.WorkspaceDirectory, int16(ClaimHeld), now); err != nil {
		return nil, false, err
	}
	if d.Store != nil {
		if err := d.Store(ctx, tx, r); err != nil {
			return nil, false, err
		}
	}
	return r, true, nil
}

// LockDirectDemand serializes admission and cancellation for a vendor
// demand in an organization until the transaction ends.
func LockDirectDemand(ctx context.Context, tx pgx.Tx, in integration.Integration, vendorRequestID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(
		hashtextextended('sandrun.direct-demand:' || $1::uuid::text || ':' || $2::smallint::text || ':' || $3::text, 0))`,
		in.OrganizationID, int16(in.Vendor), vendorRequestID)
	return err
}

// OpenClaim returns the claim of the open request of a vendor request of an
// integration's organization and that request, or nil. The claim creation
// times do not decide it; see openClaim.
func (h *Hub) OpenClaim(ctx context.Context, q db.Querier, in integration.Integration, vendorRequestID string) (*Claim, *work.Request, error) {
	return h.openClaim(ctx, q, in.OrganizationID, in.Vendor, vendorRequestID)
}

// Integrations returns the integration store.
func (h *Hub) Integrations() *integration.Store { return h.integrations }
