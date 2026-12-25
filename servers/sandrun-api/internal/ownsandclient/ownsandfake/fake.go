// SPDX-License-Identifier: FSL-1.1-ALv2

// Package ownsandfake is an in-memory fake of the OwnSand API for sandrun-api
// tests. It implements ownsandclient.Factory and Client: API keys that
// belong to fake organizations, devices, templates, and sandboxes with a
// capacity limit, the idempotency of CreateSandbox, guest files and execs.
// It is not a model of the OwnSand scheduler: a test sets the capacity
// (MaxSandboxes), scripts CreateSandbox errors and ends sandboxes itself.
// Its own errors are wire errors (connect.NewWireError), as OwnSand sends
// them; a scripted error made with connect.NewError models a transport
// failure or an intermediary's answer.
package ownsandfake

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"math"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

// ExecFunc runs a fake exec. It may send events through p.OnEvent and must
// return when ctx ends (the caller's stream ended; a real command would
// keep running). Returning (nil, ctx.Err()) is a valid stream end.
type ExecFunc func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error)

// AttachFunc continues a fake exec.
type AttachFunc func(ctx context.Context, sandboxID, execID string, p ownsand.AttachParams) (*ownsand.ExecResult, error)

// Fake is the fake OwnSand API.
type Fake struct {
	mu    sync.Mutex
	orgs  map[string]*Org
	calls map[string]int
	// Exec and Attach run execs; nil runs every command with exit code 0 and
	// no output.
	Exec   ExecFunc
	Attach AttachFunc
	// createHook runs before each CreateSandbox call without the fake lock
	// (for example to stall a call until its context ends); its error is
	// the call's error.
	createHook func(context.Context, *ownsandv1.CreateSandboxRequest) error
	deleteHook func(ctx context.Context, sandboxID string) error
	pauseHook  func(ctx context.Context, sandboxID string) error
	resumeHook func(ctx context.Context, sandboxID string) error
}

// Org is one fake OwnSand organization.
type Org struct {
	ID     string
	APIKey string
	// Devices are returned by ListDevices.
	Devices []*ownsandv1.Device
	// Templates maps a template ID to its guest OS.
	Templates map[string]ownsandv1.GuestOs
	// MaxSandboxes bounds the sandboxes that hold capacity: those that are
	// neither ended nor PAUSED. CreateSandbox, and ResumeSandbox of a PAUSED
	// sandbox, fail with unavailable beyond it. Zero means no limit.
	MaxSandboxes int
	// PauseError and ResumeError, when set, are the errors of the next
	// PauseSandbox and ResumeSandbox calls. The sandbox does not change.
	PauseError  error
	ResumeError error
	// CreateAdmissionError, when set, rejects creates before key lookup.
	CreateAdmissionError error
	// CreateError, when set, is the error of the next CreateSandbox calls.
	CreateError error
	// CreateResponseError, when set, models a lost response: CreateSandbox
	// creates the sandbox (or finds the one of its key) and returns this
	// error instead of it.
	CreateResponseError error
	// CreateResponseRewrite, when set, rewrites the sandbox that a successful
	// CreateSandbox returns after the sandbox is stored. It models a success
	// whose sandbox or sandbox ID is missing from the reply. It runs under the
	// fake lock and gets a copy of the sandbox.
	CreateResponseRewrite func(*ownsandv1.Sandbox) *ownsandv1.Sandbox
	// GetError, when set, is returned by GetSandbox for existing sandboxes.
	GetError error
	// GetSandboxErrors maps a sandbox ID to the error GetSandbox returns for
	// that sandbox only, so a test can fail the status read of one sandbox
	// without affecting a replacement the system creates meanwhile. It takes
	// precedence over GetError.
	GetSandboxErrors map[string]error
	// AttachError, when set, is returned by AttachExec before the sandbox is
	// looked up, as OwnSand's billing enforcement does.
	AttachError error
	// DeleteError, when set, is the error of the next DeleteSandbox calls
	// (for example a transient OwnSand failure).
	DeleteError error
	// DeletePending makes DeleteSandbox return the current state while
	// teardown is still pending, as OwnSand can do after its wait budget.
	DeletePending bool
	// FileError, when set, is returned for reads, write chunks and finalization.
	FileError error
	// OnFileRead observes the context and parameters before any chunks are
	// written. It runs without the fake lock.
	OnFileRead func(context.Context, ownsand.FileReadParams)
	// OnFileReadDone runs after the last chunk is written and before the read
	// reports success. It ignores cancellation of the context on purpose, so a
	// test can delay a successful return past the relay cutoff. It runs
	// without the fake lock.
	OnFileReadDone func(context.Context, ownsand.FileReadParams)
	// OnFileWriteFinish runs before finalizing a file write, without the fake lock.
	OnFileWriteFinish func(context.Context, ownsand.FileWriteParams) error
	// StartRunning makes new sandboxes RUNNING at once (the default);
	// false keeps them CREATING until the test calls SetRunning.
	StartRunning bool

	sandboxes map[string]*fakeSandbox
	keys      map[string]string // idempotency key -> sandbox ID
	// requests holds the encoded request of each key: like OwnSand, a key
	// that comes again with other parameters fails with already_exists.
	requests map[string][]byte
	// keyCreatedAt holds when each key was stored. Like OwnSand, a key is
	// retained for createKeyRetention; the sandbox it created lives on.
	keyCreatedAt map[string]time.Time
}

type fakeSandbox struct {
	sb    *ownsandv1.Sandbox
	files map[string][]byte
	// writes holds FileWrite operations by ID. A nil entry marks an expired
	// completion so a late retry cannot start a new write.
	writes map[string]*fakeWrite
	// reads keeps the binding and snapshot of each read ID. A nil entry marks
	// an expired snapshot so a late retry, also at offset zero, cannot bind a
	// new one.
	reads map[string]*fakeRead
}

type fakeRead struct {
	path        string
	bindingSalt []byte
	data        []byte
	// open counts the calls that currently serve the snapshot. An open call
	// keeps the snapshot alive.
	open int
	// lastEnd is when the latest call for the snapshot ended (or when it was
	// bound, while its first call is open). An idle snapshot expires
	// readIdleRetention after it.
	lastEnd time.Time
}

type fakeWrite struct {
	path        string
	bindingSalt []byte
	ranges      []writeRange // sorted, with overlaps and adjacent ranges merged
	completion  *fakeWriteCompletion
	// lastChunkAt is when the write accepted its latest chunk (or was
	// created). An unfinished write expires writeIdleRetention after it.
	lastChunkAt time.Time
}

type writeRange struct {
	start int64
	data  []byte
}

func (r writeRange) end() int64 {
	return r.start + int64(len(r.data))
}

type fakeWriteCompletion struct {
	result    *ownsandv1.WriteFileResponse
	digest    [sha256.Size]byte
	mode      uint32
	expiresAt time.Time
}

// writeReplayRetention is how long a completed write answers a replayed finish.
const writeReplayRetention = 15 * time.Minute

// defaultFileMode is the file mode OwnSand gives a written file when the finish
// request leaves the mode zero. The fake normalizes the mode before it stores or
// compares it, so a replay that spells the default as zero or as 0o644 matches.
const defaultFileMode uint32 = 0o644

// createKeyRetention is how long OwnSand keeps a create idempotency key for
// replay and lookup. It is independent of the lifetime of the sandbox.
const createKeyRetention = 24 * time.Hour

// createKeyID returns the sandbox ID of a retained create key. A key expires
// once createKeyRetention has elapsed since it was stored. Callers hold the
// fake lock.
func (o *Org) createKeyID(key string) (string, bool) {
	id, ok := o.keys[key]
	if !ok || !time.Now().Before(o.keyCreatedAt[key].Add(createKeyRetention)) {
		return "", false
	}
	return id, true
}

// writeIdleRetention is how long an unfinished write survives without an
// accepted chunk. OwnSand answers not_found after that idle time.
const writeIdleRetention = 15 * time.Minute

// readIdleRetention is how long OwnSand keeps a read snapshot after the last
// call for its read ID ends. OwnSand answers not_found after that idle time.
const readIdleRetention = 15 * time.Minute

// New returns an empty fake.
func New() *Fake {
	return &Fake{orgs: map[string]*Org{}, calls: map[string]int{}}
}

// AddOrg adds an organization with one API key.
func (f *Fake) AddOrg(id, apiKey string) *Org {
	f.mu.Lock()
	defer f.mu.Unlock()
	if o, ok := f.orgs[id]; ok {
		o.APIKey = apiKey
		return o
	}
	o := &Org{ID: id, APIKey: apiKey, Templates: map[string]ownsandv1.GuestOs{}, StartRunning: true,
		sandboxes: map[string]*fakeSandbox{}, keys: map[string]string{}, requests: map[string][]byte{}, keyCreatedAt: map[string]time.Time{}}
	f.orgs[id] = o
	return o
}

// Update runs fn with the fake lock held, so a test can change an
// organization's fields safely.
func (f *Fake) Update(orgID string, fn func(o *Org)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f.orgs[orgID])
}

// RevokeKey makes the organization's key invalid (unauthenticated).
func (f *Fake) RevokeKey(id string) { f.Update(id, func(o *Org) { o.APIKey = "" }) }

// SetTemplate records a template of an organization.
func (f *Fake) SetTemplate(orgID, templateID string, guest ownsandv1.GuestOs) {
	f.Update(orgID, func(o *Org) { o.Templates[templateID] = guest })
}

// SetDevices replaces the devices of an organization.
func (f *Fake) SetDevices(orgID string, devices ...*ownsandv1.Device) {
	f.Update(orgID, func(o *Org) { o.Devices = devices })
}

// Calls returns the number of calls of an RPC.
func (f *Fake) Calls(rpc string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[rpc]
}

// Sandboxes returns copies of the sandboxes of an organization, oldest
// first.
func (f *Fake) Sandboxes(orgID string) []*ownsandv1.Sandbox {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*ownsandv1.Sandbox
	for _, s := range f.orgs[orgID].sandboxes {
		out = append(out, proto.Clone(s.sb).(*ownsandv1.Sandbox))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].GetSandboxId() < out[j].GetSandboxId() })
	return out
}

// Active returns the number of sandboxes that are not ended.
func (f *Fake) Active(orgID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.orgs[orgID].active()
}

func (o *Org) active() int {
	n := 0
	for _, s := range o.sandboxes {
		if !ownsand.IsTerminal(s.sb.GetState()) {
			n++
		}
	}
	return n
}

// holding returns the number of sandboxes that hold vCPUs and memory: a
// PAUSED sandbox has its memory state on disk and holds none.
func (o *Org) holding() int {
	n := 0
	for _, s := range o.sandboxes {
		if !ownsand.IsTerminal(s.sb.GetState()) && s.sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
			n++
		}
	}
	return n
}

// SetRunning moves a CREATING sandbox to RUNNING.
func (f *Fake) SetRunning(orgID, sandboxID string) {
	f.Update(orgID, func(o *Org) { o.sandboxes[sandboxID].sb.State = ownsandv1.SandboxState_SANDBOX_STATE_RUNNING })
}

// EndSandbox ends a sandbox with an OwnSand end reason, as a TTL or a
// device removal does.
func (f *Fake) EndSandbox(orgID, sandboxID string, reason ownsandv1.SandboxEndReason, state ownsandv1.SandboxState) {
	f.Update(orgID, func(o *Org) {
		s := o.sandboxes[sandboxID]
		s.sb.State = state
		s.sb.EndReason = &reason
	})
}

// SetSandboxState sets a sandbox's current state without assigning an end reason.
func (f *Fake) SetSandboxState(orgID, sandboxID string, state ownsandv1.SandboxState) {
	f.Update(orgID, func(o *Org) {
		o.sandboxes[sandboxID].sb.State = state
	})
}

// File returns a guest file of a sandbox.
func (f *Fake) File(orgID, sandboxID, path string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.orgs[orgID].sandboxes[sandboxID].files[path]
	return append([]byte(nil), b...), ok
}

// Files returns copies of every guest file of a sandbox by path.
func (f *Fake) Files(orgID, sandboxID string) map[string][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string][]byte{}
	for p, b := range f.orgs[orgID].sandboxes[sandboxID].files {
		out[p] = append([]byte(nil), b...)
	}
	return out
}

// SetFile writes a guest file of a sandbox.
func (f *Fake) SetFile(orgID, sandboxID, path string, data []byte) {
	f.Update(orgID, func(o *Org) { o.sandboxes[sandboxID].files[path] = append([]byte(nil), data...) })
}

// New implements ownsandclient.Factory.
func (f *Fake) New(ownsandOrganizationID, apiKey string) (ownsandclient.Client, error) {
	return &client{f: f, org: ownsandOrganizationID, key: apiKey}, nil
}

type client struct {
	f   *Fake
	org string
	key string
}

// begin checks the key like ownsand-api: an unknown key is unauthenticated,
// and a key of another organization gets not_found for this organization.
// It returns the organization with the fake lock held.
func (c *client) begin(rpc string) (*Org, error) {
	c.f.mu.Lock()
	c.f.calls[rpc]++
	o, err := c.lookupOrg()
	if err != nil {
		c.f.mu.Unlock()
	}
	return o, err
}

// lookupOrg checks the credential while the caller holds the fake lock.
func (c *client) lookupOrg() (*Org, error) {
	for _, o := range c.f.orgs {
		if o.APIKey != "" && o.APIKey == c.key {
			if o.ID != c.org {
				return nil, connect.NewWireError(connect.CodeNotFound, errors.New("organization not found"))
			}
			return o, nil
		}
	}
	return nil, connect.NewWireError(connect.CodeUnauthenticated, errors.New("invalid API key"))
}

// ListDevices returns every configured device that is not removed, like the
// OwnSand handler, which excludes REMOVED devices when the request has no state
// filter. Devices with an unspecified state stay listed.
func (c *client) ListDevices(ctx context.Context) ([]*ownsandv1.Device, error) {
	o, err := c.begin("ListDevices")
	if err != nil {
		return nil, err
	}
	defer c.f.mu.Unlock()
	out := make([]*ownsandv1.Device, 0, len(o.Devices))
	for _, d := range o.Devices {
		if d.GetState() == ownsandv1.DeviceState_DEVICE_STATE_REMOVED {
			continue
		}
		out = append(out, proto.Clone(d).(*ownsandv1.Device))
	}
	return out, nil
}

func (c *client) TemplateGuestOS(ctx context.Context, templateID string) (ownsandv1.GuestOs, error) {
	o, err := c.begin("ListTemplates")
	if err != nil {
		return 0, err
	}
	defer c.f.mu.Unlock()
	g, ok := o.Templates[templateID]
	if !ok {
		return 0, connect.NewWireError(connect.CodeNotFound, errors.New("template not found"))
	}
	return g, nil
}

// SetCreateHook sets the hook that runs before each CreateSandbox call; nil
// removes it.
func (f *Fake) SetCreateHook(fn func(ctx context.Context) error) {
	if fn == nil {
		f.SetCreateRequestHook(nil)
		return
	}
	f.SetCreateRequestHook(func(ctx context.Context, _ *ownsandv1.CreateSandboxRequest) error { return fn(ctx) })
}

// SetCreateRequestHook sets a hook that can inspect each CreateSandbox request.
// A nil hook removes it.
func (f *Fake) SetCreateRequestHook(fn func(context.Context, *ownsandv1.CreateSandboxRequest) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createHook = fn
}

func (c *client) CreateSandbox(ctx context.Context, req *ownsandv1.CreateSandboxRequest) (*ownsandv1.Sandbox, error) {
	c.f.mu.Lock()
	hook := c.f.createHook
	c.f.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, req); err != nil {
			return nil, err
		}
	}
	o, err := c.begin("CreateSandbox")
	if err != nil {
		return nil, err
	}
	defer c.f.mu.Unlock()
	// OwnSand authorizes the request organization before it creates a sandbox and
	// answers not_found for an organization-scoped key of another organization.
	// Reject an explicit organization_id that differs from the client organization
	// here, before any admission, key or sandbox state changes.
	if orgID := req.GetOrganizationId(); orgID != "" && orgID != o.ID {
		return nil, connect.NewWireError(connect.CodeNotFound, errors.New("organization not found"))
	}
	if o.CreateAdmissionError != nil {
		return nil, o.CreateAdmissionError
	}
	if req.GetIdempotencyKey() == "" || req.GetPlacement().GetDeviceId() != "" {
		return nil, connect.NewWireError(connect.CodeInvalidArgument, errors.New("SandRun sends an idempotency key and no device ID"))
	}
	// Match and store the same normalized request snapshot so later caller edits
	// cannot change the sandbox and an omitted organization_id equals the explicit one.
	req = o.normalizeCreateRequest(req)
	encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return nil, err
	}
	if id, ok := o.createKeyID(req.GetIdempotencyKey()); ok {
		if !bytes.Equal(o.requests[req.GetIdempotencyKey()], encoded) {
			return nil, connect.NewWireError(connect.CodeAlreadyExists, errors.New("the idempotency_key was used with other parameters"))
		}
		if o.CreateResponseError != nil {
			return nil, o.CreateResponseError
		}
		return o.createReply(o.sandboxes[id].sb), nil
	}
	if o.CreateError != nil {
		return nil, o.CreateError
	}
	if o.MaxSandboxes > 0 && o.holding() >= o.MaxSandboxes {
		return nil, connect.NewWireError(connect.CodeUnavailable, errors.New("no device has free capacity"))
	}
	guest := ownsandv1.GuestOs(req.GetSource().GetBaseImage())
	if templateID := req.GetSource().GetTemplateId(); templateID != "" {
		var exists bool
		guest, exists = o.Templates[templateID]
		if !exists {
			return nil, connect.NewWireError(connect.CodeNotFound, errors.New("template not found"))
		}
	}
	id, _ := uuidv7.NewString()
	state := ownsandv1.SandboxState_SANDBOX_STATE_CREATING
	if o.StartRunning {
		state = ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
	}
	sb := &ownsandv1.Sandbox{
		SandboxId: id, OrganizationId: o.ID, DeviceId: "device-" + strconv.Itoa(len(o.sandboxes)%2), State: state, GuestOs: guest,
		Source: req.GetSource(), Resources: req.GetResources(), Labels: req.GetLabels(), IdleTtl: req.GetIdleTtl(), MaxTtl: req.GetMaxTtl(),
	}
	o.sandboxes[id] = &fakeSandbox{sb: sb, files: map[string][]byte{}, writes: map[string]*fakeWrite{}, reads: map[string]*fakeRead{}}
	o.keys[req.GetIdempotencyKey()] = id
	o.requests[req.GetIdempotencyKey()] = encoded
	o.keyCreatedAt[req.GetIdempotencyKey()] = time.Now()
	if o.CreateResponseError != nil {
		return nil, o.CreateResponseError
	}
	return o.createReply(sb), nil
}

// normalizeCreateRequest returns a clone of req with an omitted organization_id
// set to the organization of the client. The SDK fills organization_id with the
// client default before it sends a request, so an omitted and an explicit
// organization_id are the same request and must encode to the same bytes. The
// caller's request stays unchanged.
func (o *Org) normalizeCreateRequest(req *ownsandv1.CreateSandboxRequest) *ownsandv1.CreateSandboxRequest {
	normalized := proto.CloneOf(req)
	if normalized.GetOrganizationId() == "" {
		normalized.OrganizationId = o.ID
	}
	return normalized
}

// createReply returns the sandbox of a successful CreateSandbox, rewritten by
// CreateResponseRewrite when it is set.
func (o *Org) createReply(sb *ownsandv1.Sandbox) *ownsandv1.Sandbox {
	reply := proto.Clone(sb).(*ownsandv1.Sandbox)
	if o.CreateResponseRewrite != nil {
		return o.CreateResponseRewrite(reply)
	}
	return reply
}

func (c *client) GetSandboxByCreateRequest(_ context.Context, req *ownsandv1.CreateSandboxRequest) (*ownsandv1.Sandbox, error) {
	o, err := c.begin("GetSandboxByCreateRequest")
	if err != nil {
		return nil, err
	}
	defer c.f.mu.Unlock()
	id, ok := o.createKeyID(req.GetIdempotencyKey())
	orgID := req.GetOrganizationId()
	if !ok || (orgID != "" && orgID != o.ID) {
		return nil, connect.NewWireError(connect.CodeNotFound, errors.New("sandbox create key not found"))
	}
	encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(o.normalizeCreateRequest(req))
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(o.requests[req.GetIdempotencyKey()], encoded) {
		return nil, connect.NewWireError(connect.CodeAlreadyExists, errors.New("the idempotency_key was used with other parameters"))
	}
	return proto.Clone(o.sandboxes[id].sb).(*ownsandv1.Sandbox), nil
}

func (c *client) ListSandboxPage(_ context.Context, pageToken string) (*ownsandv1.ListSandboxesResponse, error) {
	o, err := c.begin("ListSandboxes")
	if err != nil {
		return nil, err
	}
	defer c.f.mu.Unlock()

	ids := make([]string, 0, len(o.sandboxes))
	for id, sandbox := range o.sandboxes {
		if id > pageToken && !ownsand.IsTerminal(sandbox.sb.GetState()) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	page := &ownsandv1.ListSandboxesResponse{}
	if len(ids) >= 200 {
		ids = ids[:200]
		page.NextPageToken = ids[len(ids)-1]
	}
	for _, id := range ids {
		page.Sandboxes = append(page.Sandboxes, proto.Clone(o.sandboxes[id].sb).(*ownsandv1.Sandbox))
	}
	return page, nil
}

func (c *client) sandbox(rpc, id string) (*Org, *fakeSandbox, error) {
	o, err := c.begin(rpc)
	if err != nil {
		return nil, nil, err
	}
	s, err := o.lookupSandbox(id)
	if err != nil {
		c.f.mu.Unlock()
		return nil, nil, err
	}
	return o, s, nil
}

func (o *Org) lookupSandbox(id string) (*fakeSandbox, error) {
	s, ok := o.sandboxes[id]
	if !ok {
		return nil, connect.NewWireError(connect.CodeNotFound, errors.New("sandbox not found"))
	}
	return s, nil
}

func (c *client) GetSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error) {
	o, s, err := c.sandbox("GetSandbox", sandboxID)
	if err != nil {
		return nil, err
	}
	defer c.f.mu.Unlock()
	if err := o.GetSandboxErrors[sandboxID]; err != nil {
		return nil, err
	}
	if o.GetError != nil {
		return nil, o.GetError
	}
	return proto.Clone(s.sb).(*ownsandv1.Sandbox), nil
}

// SetDeleteHook sets the hook that runs before each DeleteSandbox call. The
// hook runs without the fake lock. Passing nil removes it.
func (f *Fake) SetDeleteHook(fn func(ctx context.Context) error) {
	if fn == nil {
		f.SetDeleteRequestHook(nil)
		return
	}
	f.SetDeleteRequestHook(func(ctx context.Context, _ string) error { return fn(ctx) })
}

// SetDeleteRequestHook sets the delete hook and gives it the sandbox ID.
// The hook runs without the fake lock. Passing nil removes it.
func (f *Fake) SetDeleteRequestHook(fn func(ctx context.Context, sandboxID string) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleteHook = fn
}

func (c *client) DeleteSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error) {
	c.f.mu.Lock()
	hook := c.f.deleteHook
	c.f.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, sandboxID); err != nil {
			return nil, err
		}
	}
	o, s, err := c.sandbox("DeleteSandbox", sandboxID)
	if err != nil {
		return nil, err
	}
	defer c.f.mu.Unlock()
	if o.DeleteError != nil {
		return nil, o.DeleteError
	}
	if !o.DeletePending && !ownsand.IsTerminal(s.sb.GetState()) {
		reason := ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER
		s.sb.State, s.sb.EndReason = ownsandv1.SandboxState_SANDBOX_STATE_DELETED, &reason
	}
	return proto.Clone(s.sb).(*ownsandv1.Sandbox), nil
}

// SetPauseHook sets the hook that runs before each PauseSandbox call, and
// SetResumeHook the one before each ResumeSandbox call. A hook runs without the
// fake lock, and its error is the answer of the call. Passing nil removes it.
func (f *Fake) SetPauseHook(fn func(ctx context.Context, sandboxID string) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pauseHook = fn
}

// SetResumeHook sets the resume hook; see SetPauseHook.
func (f *Fake) SetResumeHook(fn func(ctx context.Context, sandboxID string) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resumeHook = fn
}

func (c *client) PauseSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error) {
	return c.pauseOrResume(ctx, sandboxID, true)
}

func (c *client) ResumeSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error) {
	return c.pauseOrResume(ctx, sandboxID, false)
}

// pauseOrResume follows the OwnSand state rules: both RPCs accept a RUNNING and
// a PAUSED sandbox, answer unavailable for an UNREACHABLE one and
// failed_precondition for every other state.
func (c *client) pauseOrResume(ctx context.Context, sandboxID string, pause bool) (*ownsandv1.Sandbox, error) {
	rpc, target := "ResumeSandbox", ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
	c.f.mu.Lock()
	hook := c.f.resumeHook
	if pause {
		rpc, target, hook = "PauseSandbox", ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, c.f.pauseHook
	}
	c.f.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, sandboxID); err != nil {
			return nil, err
		}
	}
	o, s, err := c.sandbox(rpc, sandboxID)
	if err != nil {
		return nil, err
	}
	defer c.f.mu.Unlock()
	injected := o.ResumeError
	if pause {
		injected = o.PauseError
	}
	if injected != nil {
		return nil, injected
	}
	switch s.sb.GetState() {
	case ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED:
	case ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE:
		return nil, connect.NewWireError(connect.CodeUnavailable, errors.New("the sandbox is UNREACHABLE"))
	default:
		return nil, connect.NewWireError(connect.CodeFailedPrecondition, errors.New("the sandbox can be neither paused nor resumed"))
	}
	if !pause && s.sb.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED && o.MaxSandboxes > 0 && o.holding() >= o.MaxSandboxes {
		return nil, connect.NewWireError(connect.CodeUnavailable, errors.New("the device has no free capacity to resume the sandbox"))
	}
	s.sb.State = target
	return proto.Clone(s.sb).(*ownsandv1.Sandbox), nil
}

// running checks that a sandbox can serve a data path operation.
func (c *client) running(rpc, id string) error {
	_, s, err := c.sandbox(rpc, id)
	if err != nil {
		return err
	}
	defer c.f.mu.Unlock()
	return s.requireRunning()
}

func (s *fakeSandbox) requireRunning() error {
	if s.sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		return connect.NewWireError(connect.CodeFailedPrecondition, errors.New("sandbox is not running"))
	}
	return nil
}

func (c *client) Exec(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
	if err := c.running("Exec", sandboxID); err != nil {
		return nil, err
	}
	if fn := c.f.execFunc(); fn != nil {
		return fn(ctx, sandboxID, p)
	}
	code := int64(0)
	return &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
}

func (c *client) AttachExec(ctx context.Context, sandboxID, execID string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
	c.f.mu.Lock()
	// Read AttachError while f.mu is held: Fake.Update may replace it
	// concurrently, so the field must not be dereferenced after the unlock.
	var attachErr error
	if o, err := c.lookupOrg(); err == nil {
		attachErr = o.AttachError
	}
	if attachErr != nil {
		c.f.calls["AttachExec"]++
	}
	c.f.mu.Unlock()
	if attachErr != nil {
		return nil, attachErr
	}
	if err := c.running("AttachExec", sandboxID); err != nil {
		return nil, err
	}
	c.f.mu.Lock()
	fn := c.f.Attach
	c.f.mu.Unlock()
	if fn != nil {
		return fn(ctx, sandboxID, execID, p)
	}
	return nil, connect.NewWireError(connect.CodeNotFound, errors.New("exec not found"))
}

func (f *Fake) execFunc() ExecFunc {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Exec
}

// SetExec replaces the exec functions.
func (f *Fake) SetExec(exec ExecFunc, attach AttachFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Exec, f.Attach = exec, attach
}

// readChunk is the chunk size of fake reads.
const readChunk = 1000

func (c *client) ReadFile(ctx context.Context, sandboxID string, p ownsand.FileReadParams, w io.Writer) (int64, error) {
	if err := c.running("ReadFile", sandboxID); err != nil {
		// An admission error sends no bytes, so the next undelivered offset stays
		// at the requested one, like the SDK's ReadFileFrom. A negative offset
		// resumes from the start.
		return max(p.Offset, 0), err
	}
	// Reject before binding a read snapshot: a negative offset would panic on the
	// slice below and must leave no recorded read behind.
	if p.Offset < 0 {
		return 0, connect.NewWireError(connect.CodeInvalidArgument, errors.New("offset must not be negative"))
	}
	// A canceled read must not bind a snapshot, like the real client, which
	// checks cancellation before routing: a retry with a fresh salt or a
	// replaced file would otherwise hit the stale binding.
	if err := ctx.Err(); err != nil {
		return p.Offset, err
	}
	c.f.mu.Lock()
	org := c.f.orgs[c.org]
	// An error before any byte reaches w leaves the next undelivered offset at
	// the requested one, so the caller resumes from there. p.Offset is not
	// negative here.
	if err := org.FileError; err != nil {
		c.f.mu.Unlock()
		return p.Offset, err
	}
	s := org.sandboxes[sandboxID]
	snap, ok := s.reads[p.ReadID]
	if ok && (snap == nil || snap.expired(time.Now())) {
		s.reads[p.ReadID] = nil
		c.f.mu.Unlock()
		return p.Offset, connect.NewWireError(connect.CodeNotFound, errors.New("read expired"))
	}
	if ok && (snap.path != p.Path || !bytes.Equal(snap.bindingSalt, p.BindingSalt)) {
		c.f.mu.Unlock()
		return p.Offset, connect.NewWireError(connect.CodePermissionDenied, errors.New("request does not match the recorded operation"))
	}
	if !ok {
		src, exists := s.files[p.Path]
		if !exists {
			c.f.mu.Unlock()
			return p.Offset, connect.NewWireError(connect.CodeNotFound, errors.New("no such file"))
		}
		snap = &fakeRead{path: p.Path, bindingSalt: bytes.Clone(p.BindingSalt), data: bytes.Clone(src), lastEnd: time.Now()}
		s.reads[p.ReadID] = snap
	}
	// The snapshot stays alive while this call is open; its idle window starts
	// when the last open call ends.
	snap.open++
	defer func() {
		c.f.mu.Lock()
		defer c.f.mu.Unlock()
		snap.open--
		snap.lastEnd = time.Now()
	}()
	onRead := org.OnFileRead
	onReadDone := org.OnFileReadDone
	c.f.mu.Unlock()
	// Cancellation may have arrived while binding the snapshot; honor it before
	// any read work, including for empty files and reads at the end of the file,
	// which never enter the chunk loop below.
	if err := ctx.Err(); err != nil {
		return p.Offset, err
	}
	if onRead != nil {
		onRead(ctx, p)
		// The hook may cancel the context; report it instead of declaring EOF.
		if err := ctx.Err(); err != nil {
			return p.Offset, err
		}
	}
	size := int64(len(snap.data))
	if p.Offset > size {
		return p.Offset, connect.NewWireError(connect.CodeOutOfRange, errors.New("offset is beyond the end of the file"))
	}
	for off := p.Offset; off < size; {
		if err := ctx.Err(); err != nil {
			return off, err
		}
		end := min(off+readChunk, size)
		chunk := snap.data[off:end]
		if n, err := w.Write(chunk); err != nil {
			if n > 0 {
				off += int64(min(n, len(chunk)))
			}
			return off, err
		}
		off = end
	}
	if onReadDone != nil {
		onReadDone(ctx, p)
	}
	return size, nil
}

// expired reports whether no call is open for the snapshot and its idle
// window has passed. Callers hold the fake lock.
func (r *fakeRead) expired(now time.Time) bool {
	return r.open == 0 && !now.Before(r.lastEnd.Add(readIdleRetention))
}

func (c *client) OpenFileWrite(sandboxID string, p ownsand.FileWriteParams) (ownsandclient.FileWrite, error) {
	p.BindingSalt = bytes.Clone(p.BindingSalt)
	return &fileWrite{c: c, sandboxID: sandboxID, p: p}, nil
}

type fileWrite struct {
	c         *client
	sandboxID string
	p         ownsand.FileWriteParams
}

func (w *fileWrite) WriteChunk(ctx context.Context, offset int64, data []byte) (*ownsandv1.WriteFileResponse, error) {
	return w.send(ctx, offset, data, nil)
}

func (w *fileWrite) Finish(ctx context.Context, offset int64, data []byte, sizeBytes int64, mode uint32) (*ownsandv1.WriteFileResponse, error) {
	if mode == 0 {
		mode = defaultFileMode
	}
	return w.send(ctx, offset, data, &ownsandv1.WriteFileFinish{SizeBytes: sizeBytes, Mode: mode})
}

// writeTarget validates a write while the caller holds the fake lock.
func (w *fileWrite) writeTarget(ctx context.Context, offset int64, length int) (*Org, *fakeSandbox, *fakeWrite, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	org, err := w.c.lookupOrg()
	if err != nil {
		return nil, nil, nil, err
	}
	s, err := org.lookupSandbox(w.sandboxID)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := s.requireRunning(); err != nil {
		return nil, nil, nil, err
	}
	if err := org.FileError; err != nil {
		return nil, nil, nil, err
	}
	if offset < 0 || offset > math.MaxInt64-int64(length) {
		return nil, nil, nil, connect.NewWireError(connect.CodeInvalidArgument, errors.New("invalid write range"))
	}
	fw, exists := s.writes[w.p.WriteID]
	if !exists {
		return org, s, nil, nil
	}
	if fw == nil || fw.expired(time.Now()) {
		s.writes[w.p.WriteID] = nil
		return nil, nil, nil, connect.NewWireError(connect.CodeNotFound, errors.New("write expired"))
	}
	if w.p.Path != fw.path || !bytes.Equal(w.p.BindingSalt, fw.bindingSalt) {
		return nil, nil, nil, &ownsand.DataPathError{
			Operation:   "write-file",
			OperationID: w.p.WriteID,
			Err:         connect.NewWireError(connect.CodePermissionDenied, errors.New("request does not match the recorded operation")),
		}
	}
	return org, s, fw, nil
}

// expired reports whether the write is past its completed-write replay window
// or, when unfinished, past its idle deadline.
func (fw *fakeWrite) expired(now time.Time) bool {
	if fw.completion != nil {
		return !now.Before(fw.completion.expiresAt)
	}
	return !now.Before(fw.lastChunkAt.Add(writeIdleRetention))
}

func (w *fileWrite) send(ctx context.Context, offset int64, data []byte, finish *ownsandv1.WriteFileFinish) (*ownsandv1.WriteFileResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f := w.c.f
	f.mu.Lock()
	f.calls["WriteFile"]++
	org, s, fw, err := w.writeTarget(ctx, offset, len(data))
	if err != nil {
		f.mu.Unlock()
		return nil, err
	}
	if hook := org.OnFileWriteFinish; finish != nil && hook != nil {
		f.mu.Unlock()
		p := w.p
		p.BindingSalt = bytes.Clone(p.BindingSalt)
		if err := hook(ctx, p); err != nil {
			return nil, err
		}
		f.mu.Lock()
		// The write target can change while the hook runs without the lock.
		_, s, fw, err = w.writeTarget(ctx, offset, len(data))
		if err != nil {
			f.mu.Unlock()
			return nil, err
		}
	}
	defer f.mu.Unlock()
	if fw == nil {
		fw = &fakeWrite{path: w.p.Path, bindingSalt: w.p.BindingSalt, lastChunkAt: time.Now()}
		s.writes[w.p.WriteID] = fw
	}
	if completed := fw.completion; completed != nil {
		if finish == nil {
			return nil, connect.NewWireError(connect.CodeFailedPrecondition, errors.New("write already finished"))
		}
		if offset != completed.result.GetOffset() || finish.GetSizeBytes() != completed.result.GetSizeBytes() ||
			finish.GetMode() != completed.mode || sha256.Sum256(data) != completed.digest {
			return nil, connect.NewWireError(connect.CodeFailedPrecondition, errors.New("write already finished with other finish fields"))
		}
		return proto.CloneOf(completed.result), nil
	}
	if err := fw.stage(offset, data); err != nil {
		return nil, err
	}
	fw.lastChunkAt = time.Now()
	res := &ownsandv1.WriteFileResponse{WriteId: w.p.WriteID, Offset: offset, Length: int64(len(data))}
	if finish != nil {
		var contents []byte
		switch {
		case len(fw.ranges) == 0:
		case len(fw.ranges) == 1 && fw.ranges[0].start == 0:
			contents = fw.ranges[0].data
		default:
			return nil, connect.NewWireError(connect.CodeFailedPrecondition, errors.New("the written ranges do not cover the file"))
		}
		if int64(len(contents)) != finish.GetSizeBytes() {
			return nil, connect.NewWireError(connect.CodeFailedPrecondition, errors.New("the written ranges do not cover the size"))
		}
		s.files[fw.path] = contents
		res.Finished, res.SizeBytes = true, finish.GetSizeBytes()
		fw.ranges = nil
		fw.completion = &fakeWriteCompletion{
			result:    proto.CloneOf(res),
			digest:    sha256.Sum256(data),
			mode:      finish.GetMode(),
			expiresAt: time.Now().Add(writeReplayRetention),
		}
	}
	return res, nil
}

func (fw *fakeWrite) stage(offset int64, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	end := offset + int64(len(data))
	first := sort.Search(len(fw.ranges), func(i int) bool { return fw.ranges[i].end() >= offset })
	last := first
	// Check every overlap before changing any staged bytes.
	for last < len(fw.ranges) && fw.ranges[last].start <= end {
		r := fw.ranges[last]
		lo, hi := max(r.start, offset), min(r.end(), end)
		if lo < hi && !bytes.Equal(r.data[lo-r.start:hi-r.start], data[lo-offset:hi-offset]) {
			return connect.NewWireError(connect.CodeFailedPrecondition, errors.New("chunk overlaps written bytes with different content"))
		}
		last++
	}

	var merged writeRange
	if first < last && fw.ranges[first].start <= offset {
		merged = fw.ranges[first]
		if mergedEnd := merged.end(); mergedEnd < end {
			merged.data = append(merged.data, data[mergedEnd-offset:]...)
		}
	} else {
		merged = writeRange{start: offset, data: bytes.Clone(data)}
	}
	if first < last {
		tail := fw.ranges[last-1]
		if mergedEnd := merged.end(); mergedEnd < tail.end() {
			merged.data = append(merged.data, tail.data[mergedEnd-tail.start:]...)
		}
	}
	fw.ranges = slices.Replace(fw.ranges, first, last, merged)
	return nil
}
