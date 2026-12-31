// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/ownsand/validate"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Resources are the resources of a new sandbox. All three are required.
type Resources struct {
	VCPUCount int32
	MemoryMiB int64
	DiskGiB   int64
}

// CreateSandboxParams describes a new sandbox. Set exactly one of
// BaseImage, SnapshotID and TemplateID. IdleTTL and Resources are required;
// the SDK has no default TTL.
type CreateSandboxParams struct {
	// OrganizationID overrides the client default.
	OrganizationID string
	BaseImage      ownsandv1.BaseImage
	SnapshotID     string
	TemplateID     string
	Resources      Resources
	// IdleTTL is greater than zero and at most MaxTTL, or at most 7 days when
	// MaxTTL is zero.
	IdleTTL time.Duration
	// MaxTTL is at most 7 days. Zero sends no max_ttl: the sandbox then has no
	// maximum lifetime and ends only by a delete, its idle TTL, the removal of
	// its device, the deletion of its organization or a failure.
	MaxTTL time.Duration
	// Priority defaults to NORMAL. MaxQueueWait enables queueing for up to
	// 24 hours on a transient placement refusal. Zero requires immediate placement.
	Priority     ownsandv1.SandboxPriority
	MaxQueueWait time.Duration
	// DeviceID pins the sandbox to one device.
	DeviceID string
	// HostOS and Arch filter the device. Nil means no filter.
	HostOS *ownsandv1.HostOs
	Arch   *ownsandv1.Arch
	// Network is the network mode. UNSPECIFIED sends no network message,
	// which the server treats as OUTBOUND.
	Network ownsandv1.NetworkMode
	// Labels must not contain secrets.
	Labels map[string]string
}

// request builds the CreateSandboxRequest with the given idempotency key.
// The request owns every value it holds: CreateSandbox sends one request for
// all retries of an idempotency key, so a caller that changes Labels, HostOS
// or Arch after the first attempt must not change a retry.
func (p *CreateSandboxParams) request(org, key string) *ownsandv1.CreateSandboxRequest {
	req := &ownsandv1.CreateSandboxRequest{
		OrganizationId: org,
		IdempotencyKey: key,
		Priority:       p.Priority,
		Source:         &ownsandv1.SandboxSource{},
		Resources: &ownsandv1.Resources{
			VcpuCount: p.Resources.VCPUCount,
			MemoryMib: p.Resources.MemoryMiB,
			DiskGib:   p.Resources.DiskGiB,
		},
		// maps.Clone keeps a nil map nil and an empty map empty.
		Labels: maps.Clone(p.Labels),
	}
	// Each source counts once, so validation rejects zero or several.
	switch {
	case p.BaseImage != ownsandv1.BaseImage_BASE_IMAGE_UNSPECIFIED && p.SnapshotID == "" && p.TemplateID == "":
		req.Source.Source = &ownsandv1.SandboxSource_BaseImage{BaseImage: p.BaseImage}
	case p.BaseImage == ownsandv1.BaseImage_BASE_IMAGE_UNSPECIFIED && p.SnapshotID != "" && p.TemplateID == "":
		req.Source.Source = &ownsandv1.SandboxSource_SnapshotId{SnapshotId: p.SnapshotID}
	case p.BaseImage == ownsandv1.BaseImage_BASE_IMAGE_UNSPECIFIED && p.SnapshotID == "" && p.TemplateID != "":
		req.Source.Source = &ownsandv1.SandboxSource_TemplateId{TemplateId: p.TemplateID}
	}
	if p.IdleTTL != 0 {
		req.IdleTtl = durationpb.New(p.IdleTTL)
	}
	if p.MaxQueueWait != 0 {
		req.MaxQueueWait = durationpb.New(p.MaxQueueWait)
	}
	if p.MaxTTL != 0 {
		req.MaxTtl = durationpb.New(p.MaxTTL)
	}
	if p.DeviceID != "" || p.HostOS != nil || p.Arch != nil {
		req.Placement = &ownsandv1.Placement{}
		if p.HostOS != nil {
			hostOS := *p.HostOS
			req.Placement.HostOs = &hostOS
		}
		if p.Arch != nil {
			arch := *p.Arch
			req.Placement.Arch = &arch
		}
		if p.DeviceID != "" {
			id := p.DeviceID
			req.Placement.DeviceId = &id
		}
	}
	if p.Network != ownsandv1.NetworkMode_NETWORK_MODE_UNSPECIFIED {
		req.Network = &ownsandv1.Network{Mode: p.Network}
	}
	return req
}

// WarmPoolRequest builds a pool with the same source, placement, resources,
// network and lifetime as a sandbox. Pool scheduling always yields to callers.
func (p CreateSandboxParams) WarmPoolRequest(name string, target int32) (*ownsandv1.CreateWarmPoolRequest, error) {
	r := p.request(p.OrganizationID, "")
	if err := validate.SandboxSource(r.Source); err != nil {
		return nil, err
	}
	if err := validate.Resources(r.Resources); err != nil {
		return nil, err
	}
	if err := validate.Placement(r.Placement); err != nil {
		return nil, err
	}
	if err := validate.TTL(r.IdleTtl, r.MaxTtl); err != nil {
		return nil, err
	}
	if err := validate.Labels(r.Labels); err != nil {
		return nil, err
	}
	if _, err := validate.NetworkMode(r.Network); err != nil {
		return nil, err
	}
	return &ownsandv1.CreateWarmPoolRequest{OrganizationId: r.OrganizationId, Name: name, TargetCount: target, Source: r.Source, Resources: r.Resources, Network: r.Network, Placement: r.Placement, IdleTtl: r.IdleTtl, MaxTtl: r.MaxTtl, Labels: r.Labels}, nil
}

// CreateSandbox validates the parameters, generates one idempotency key and
// sends CreateSandbox. It retries a lost response (a transport
// interruption, unavailable or deadline_exceeded) with the same key for up
// to 60 seconds. Normally the returned handle holds the sandbox in CREATING or QUEUED.
// A replay of the same idempotency key returns the sandbox in its current
// state, which can be RUNNING, PAUSED, FAILED or DELETED. So does a create
// that the control plane ended during reconciliation, before it sent the
// create to the device. Call WaitStable and check for RUNNING before you use
// the sandbox.
func (c *Client) CreateSandbox(ctx context.Context, p CreateSandboxParams) (*Sandbox, error) {
	org, err := c.organization(p.OrganizationID)
	if err != nil {
		return nil, err
	}
	key, err := uuidv7.NewString()
	if err != nil {
		return nil, err
	}
	req := p.request(org, key)
	if err := validate.CreateSandboxRequest(req); err != nil {
		return nil, err
	}
	rec := newRecovery(c.timing.createRetryWindow)
	for {
		// The first attempt is not bounded: the window starts with the
		// first lost response. Each retry is bounded by the time left in
		// the window, because a response that stalls on an open connection
		// must not outlive it (the default HTTP client has no overall
		// timeout). A timer cancels the attempt instead of a context
		// deadline, so Connect sends no timeout header and the server
		// cannot answer it first with a terminal deadline_exceeded status.
		attemptCtx, cancel := ctx, context.CancelCauseFunc(func(error) {})
		var timer *time.Timer
		if rec.inRecovery() {
			left := rec.remaining()
			if left <= 0 {
				// The caller's context has precedence over the end of the
				// window.
				if cerr := ctx.Err(); cerr != nil {
					return nil, cerr
				}
				return nil, rec.err()
			}
			attemptCtx, cancel = context.WithCancelCause(ctx)
			timer = time.AfterFunc(left, func() { cancel(errCreateDeadline) })
		}
		res, err := c.sandboxes.CreateSandbox(attemptCtx, connect.NewRequest(req))
		if timer != nil {
			timer.Stop()
		}
		retryCanceled := errors.Is(context.Cause(attemptCtx), errCreateDeadline)
		cancel(context.Canceled)
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		// Check the clock in case the retry timer callback has not run.
		if retryCanceled || rec.expired() {
			return nil, rec.err()
		}
		if err == nil {
			sb := res.Msg.GetSandbox()
			if sb == nil {
				// A successful response without its sandbox is a protocol
				// violation, not a lost response: do not retry it, because the
				// server accepted the idempotency key.
				c.logger.ErrorContext(ctx, "ownsand sandbox response missing resource", "rpc", "CreateSandbox")
				return nil, errMissingResource("CreateSandbox", "sandbox")
			}
			if sb.GetSandboxId() == "" {
				// A sandbox without an identifier cannot be watched or used, so
				// a handle for it would fail every later call. Treat it as the
				// same terminal protocol violation as a missing sandbox, and do
				// not log the sandbox contents.
				c.logger.ErrorContext(ctx, "ownsand sandbox response missing sandbox_id", "rpc", "CreateSandbox")
				return nil, errMissingResource("CreateSandbox", "sandbox_id")
			}
			c.logger.DebugContext(ctx, "ownsand sandbox created", "sandbox_id", sb.GetSandboxId())
			return c.handle(org, sb), nil
		}
		kind, delay := classify(ctx, err)
		if kind == failTerminal {
			return nil, err
		}
		rec.fail(err)
		if berr := rec.backoff(ctx, c.timing, delay); berr != nil {
			// backoff marks a window that ended during the delay with the
			// relay recovery deadline error. CreateSandbox uses no relay, so it
			// returns the last failure itself, as the expiry checks above do.
			// A context error of the caller is returned as it is.
			if errors.Is(berr, errRecoveryDeadline) {
				return nil, rec.err()
			}
			return nil, berr
		}
	}
}

// Sandbox returns a handle for an existing sandbox. org may be "" for the
// client default. A valid sandbox UUID in either hex case is stored in its
// lowercase canonical text form, so the handle spells the identifier the same
// way in Connect requests, relay request digests and peer-to-peer frames, as
// the control plane and the agent do. A value that is not a valid UUID v7 is
// kept as given, so request validation still reports it.
func (c *Client) Sandbox(org, sandboxID string) (*Sandbox, error) {
	o, err := c.organization(org)
	if err != nil {
		return nil, err
	}
	if u, perr := uuidv7.Parse(sandboxID); perr == nil {
		sandboxID = u.String()
	}
	return c.handle(o, &ownsandv1.Sandbox{SandboxId: sandboxID, OrganizationId: o}), nil
}

// errMissingResource reports a successful response that lacks the resource it
// must carry. A plain error is terminal for classify, so no retry or wait loop
// treats it as transient. The TypeScript SDK rejects the same responses.
func errMissingResource(rpc, resource string) error {
	return fmt.Errorf("ownsand: %s response carried no %s", rpc, resource)
}

// accept stores the sandbox of a successful response in the handle. It
// returns an error when the response carries no sandbox.
func (s *Sandbox) accept(rpc string, sb *ownsandv1.Sandbox) (*ownsandv1.Sandbox, error) {
	if sb == nil {
		s.c.logger.Error("ownsand sandbox response missing resource", "rpc", rpc, "sandbox_id", s.id)
		return nil, errMissingResource(rpc, "sandbox")
	}
	return s.setInfo(sb), nil
}

func (c *Client) handle(org string, sb *ownsandv1.Sandbox) *Sandbox {
	s := &Sandbox{c: c, org: org, id: sb.GetSandboxId(), info: cloneSandbox(sb)}
	s.dp = newDataPath(s)
	return s
}

// Sandbox is a handle for one sandbox. It owns at most one peer-to-peer
// session, which carries every concurrent exec and file operation of the
// handle. It is safe for concurrent use.
type Sandbox struct {
	c   *Client
	org string
	id  string
	dp  *dataPath

	mu   sync.Mutex
	info *ownsandv1.Sandbox
}

// ID returns the sandbox ID.
func (s *Sandbox) ID() string { return s.id }

// OrganizationID returns the organization of the sandbox.
func (s *Sandbox) OrganizationID() string { return s.org }

// Info returns a copy of the last sandbox record that the handle received.
// The caller may change the copy; the handle's record stays as it was.
func (s *Sandbox) Info() *ownsandv1.Sandbox {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneSandbox(s.info)
}

// cloneSandbox returns a deep copy of sb, or nil when sb is nil.
func cloneSandbox(sb *ownsandv1.Sandbox) *ownsandv1.Sandbox {
	if sb == nil {
		return nil
	}
	return proto.Clone(sb).(*ownsandv1.Sandbox)
}

func (s *Sandbox) setInfo(sb *ownsandv1.Sandbox) *ownsandv1.Sandbox {
	if sb == nil {
		return nil
	}
	// The handle keeps its own copy, so the caller can change the returned
	// record without changing what Info reports.
	cached := cloneSandbox(sb)
	s.mu.Lock()
	s.info = cached
	s.mu.Unlock()
	return sb
}

// Get reads the sandbox.
func (s *Sandbox) Get(ctx context.Context) (*ownsandv1.Sandbox, error) {
	sb, err := s.getSandbox(ctx)
	if err != nil {
		return nil, err
	}
	return s.accept("GetSandbox", sb)
}

func (s *Sandbox) getSandbox(ctx context.Context) (*ownsandv1.Sandbox, error) {
	res, err := s.c.sandboxes.GetSandbox(ctx, connect.NewRequest(&ownsandv1.GetSandboxRequest{OrganizationId: s.org, SandboxId: s.id}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetSandbox(), nil
}

// Delete deletes the sandbox and closes the handle's data path.
func (s *Sandbox) Delete(ctx context.Context) (*ownsandv1.Sandbox, error) {
	res, err := s.c.sandboxes.DeleteSandbox(ctx, connect.NewRequest(&ownsandv1.DeleteSandboxRequest{OrganizationId: s.org, SandboxId: s.id}))
	if err != nil {
		return nil, err
	}
	// The server deleted the sandbox, so the data path closes even when the
	// response lacks the sandbox record.
	s.dp.close()
	return s.accept("DeleteSandbox", res.Msg.GetSandbox())
}

// Pause pauses the sandbox.
func (s *Sandbox) Pause(ctx context.Context) (*ownsandv1.Sandbox, error) {
	res, err := s.c.sandboxes.PauseSandbox(ctx, connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: s.org, SandboxId: s.id}))
	if err != nil {
		return nil, err
	}
	return s.accept("PauseSandbox", res.Msg.GetSandbox())
}

// Resume resumes the sandbox.
func (s *Sandbox) Resume(ctx context.Context) (*ownsandv1.Sandbox, error) {
	res, err := s.c.sandboxes.ResumeSandbox(ctx, connect.NewRequest(&ownsandv1.ResumeSandboxRequest{OrganizationId: s.org, SandboxId: s.id}))
	if err != nil {
		return nil, err
	}
	return s.accept("ResumeSandbox", res.Msg.GetSandbox())
}

// Snapshot takes a snapshot of the sandbox. The snapshot starts in
// CREATING; watch it with SnapshotService.Get.
func (s *Sandbox) Snapshot(ctx context.Context) (*ownsandv1.Snapshot, error) {
	res, err := s.c.snapshots.CreateSnapshot(ctx, connect.NewRequest(&ownsandv1.CreateSnapshotRequest{OrganizationId: s.org, SandboxId: s.id}))
	if err != nil {
		return nil, err
	}
	snap := res.Msg.GetSnapshot()
	if snap == nil {
		s.c.logger.Error("ownsand snapshot response missing resource", "rpc", "CreateSnapshot", "sandbox_id", s.id)
		return nil, errMissingResource("CreateSnapshot", "snapshot")
	}
	if snap.GetSnapshotId() == "" {
		// A snapshot without an identifier cannot be looked up with
		// SnapshotService.Get. Treat it as the same terminal protocol
		// violation as a missing snapshot, and do not log the snapshot
		// contents.
		s.c.logger.Error("ownsand snapshot response missing snapshot_id", "rpc", "CreateSnapshot", "sandbox_id", s.id)
		return nil, errMissingResource("CreateSnapshot", "snapshot_id")
	}
	return snap, nil
}

// Close closes the handle's peer-to-peer session and cancels a session setup
// that is in flight: that operation returns a "sandbox handle closed" error,
// and a session that the setup still opens is closed and never installed.
// Interrupted peer operations and later operations on a closed peer-capable
// handle return the same error directly. Before delivering a peer exec event
// or file result, the SDK checks the caller's context and then the handle.
// A result that has already passed this check may finish processing. Close
// also stops a peer exec that is waiting for the sandbox to resume. The
// operation keeps bytes it has already delivered or acknowledged. Running
// execs continue on the agent and can be attached again with a new handle.
// Close is idempotent.
func (s *Sandbox) Close() error {
	s.dp.close()
	return nil
}

// Transport returns the data path transport that the handle uses now, or
// UNSPECIFIED before the first data path operation.
func (s *Sandbox) Transport() ownsandv1.DataPathTransport {
	return s.dp.current()
}

// IsStable reports whether state is a stable sandbox state: RUNNING,
// PAUSED, or the terminal FAILED or DELETED.
func IsStable(state ownsandv1.SandboxState) bool {
	switch state {
	case ownsandv1.SandboxState_SANDBOX_STATE_RUNNING,
		ownsandv1.SandboxState_SANDBOX_STATE_PAUSED,
		ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
		ownsandv1.SandboxState_SANDBOX_STATE_DELETED:
		return true
	}
	return false
}

// IsTerminal reports whether state is DELETED or FAILED.
func IsTerminal(state ownsandv1.SandboxState) bool {
	return state == ownsandv1.SandboxState_SANDBOX_STATE_DELETED || state == ownsandv1.SandboxState_SANDBOX_STATE_FAILED
}

// ErrSandboxEnded reports a sandbox that reached DELETED or FAILED while the
// SDK waited for another state.
type ErrSandboxEnded struct {
	State  ownsandv1.SandboxState
	Reason ownsandv1.SandboxEndReason
}

func (e *ErrSandboxEnded) Error() string {
	return fmt.Sprintf("ownsand: sandbox ended in %s (%s)", e.State, e.Reason)
}

// WaitStable polls GetSandbox until the sandbox is RUNNING, PAUSED, FAILED
// or DELETED and returns that record. Transient errors are retried.
func (s *Sandbox) WaitStable(ctx context.Context) (*ownsandv1.Sandbox, error) {
	return s.waitFor(ctx, nil, IsStable)
}

// waitFor polls until cond holds for the sandbox state. A non-nil handleDone
// cancels a peer exec's poll RPC or sleep when the handle closes.
func (s *Sandbox) waitFor(ctx context.Context, handleDone <-chan struct{}, cond func(ownsandv1.SandboxState) bool) (*ownsandv1.Sandbox, error) {
	pollCtx := ctx
	if handleDone != nil {
		var cancel context.CancelFunc
		pollCtx, cancel = context.WithCancel(ctx)
		defer cancel()
		go func() {
			select {
			case <-handleDone:
				cancel()
			case <-pollCtx.Done():
			}
		}()
	}
	for {
		if err := peerReceiveError(ctx, handleDone); err != nil {
			return nil, err
		}
		sb, err := s.getSandbox(pollCtx)
		// A decoded reply can return after cancellation. Check before
		// using the reply or updating the cached sandbox record.
		if waitErr := peerReceiveError(ctx, handleDone); waitErr != nil {
			return nil, waitErr
		}
		if err == nil {
			sb, err = s.accept("GetSandbox", sb)
		}
		if err != nil {
			if kind, _ := classify(ctx, err); kind == failTerminal {
				return nil, err
			}
		} else if cond(sb.GetState()) {
			return sb, nil
		}
		if err := sleep(pollCtx, s.c.timing.pollInterval); err != nil {
			if waitErr := peerReceiveError(ctx, handleDone); waitErr != nil {
				return nil, waitErr
			}
			return nil, err
		}
	}
}

// waitForResume waits until the sandbox is RUNNING. It returns
// ErrSandboxEnded when the sandbox ends first. It calls onPaused, when set,
// once at the first poll that observes the sandbox PAUSED. The control plane
// can still report RUNNING for a moment after the agent reported the pause;
// such a poll ends the wait at once and must not report a pause, because the
// exec then waits again for the same pause.
func (s *Sandbox) waitForResume(ctx context.Context, handleDone <-chan struct{}, onPaused func()) error {
	s.c.logger.DebugContext(ctx, "ownsand waiting for sandbox resume", "sandbox_id", s.id)
	sb, err := s.waitFor(ctx, handleDone, func(st ownsandv1.SandboxState) bool {
		if st == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED && onPaused != nil {
			onPaused()
			onPaused = nil
		}
		return st == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || IsTerminal(st)
	})
	if err != nil {
		return err
	}
	if IsTerminal(sb.GetState()) {
		return &ErrSandboxEnded{State: sb.GetState(), Reason: sb.GetEndReason()}
	}
	return nil
}

func isPaused(sb *ownsandv1.Sandbox) bool {
	return sb != nil && sb.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
}
