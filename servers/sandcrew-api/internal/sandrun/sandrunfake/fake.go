// SPDX-License-Identifier: FSL-1.1-ALv2

// Package sandrunfake serves an in-memory SandRun with scripted guests over
// Connect, so tests also cover the delegated client. It is for tests only.
package sandrunfake

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	v1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	rpc "github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// Token is the only access token that the fake accepts.
const Token = "fake-machine-token"

// Call is one received RPC.
type Call struct{ RPC, User, Org, Dev string }

// Fake is the server state. Its exported methods are safe for concurrent use.
type Fake struct {
	rpc.UnimplementedOrganizationServiceHandler
	rpc.UnimplementedDevSessionServiceHandler

	URL string

	mu       sync.Mutex
	changed  chan struct{}
	calls    []Call
	members  map[string]map[string]v1.Role // organization to user to role
	profiles map[string][]*v1.DevSessionProfile
	devs     map[string]*Guest
	order    []string
	hooks    map[string]func(context.Context, Call) error
	after    map[string]func(Call) error
	bridge   func(*Guest, *Exec)

	// autoRun, autoPause and autoResume finish a transition at once.
	autoRun, autoPause, autoResume bool
	maxPage                        int
	rotation                       int
	slow                           bool
	stdoutChunkSize, fileChunkSize int
}

// New starts a fake server for one test. Dev sessions start, pause and resume
// at once until the test turns that off.
func New(t testing.TB) *Fake {
	f, closeServer := Start()
	t.Cleanup(closeServer)
	return f
}

func Start() (*Fake, func()) {
	f := &Fake{changed: make(chan struct{}), members: map[string]map[string]v1.Role{}, profiles: map[string][]*v1.DevSessionProfile{},
		devs: map[string]*Guest{}, hooks: map[string]func(context.Context, Call) error{}, after: map[string]func(Call) error{},
		autoRun: true, autoPause: true, autoResume: true, maxPage: 2, stdoutChunkSize: 64 << 10, fileChunkSize: 1 << 20}
	mux := http.NewServeMux()
	mux.Handle(rpc.NewOrganizationServiceHandler(f))
	mux.Handle(rpc.NewDevSessionServiceHandler(f))
	s := httptest.NewServer(mux)
	f.URL = s.URL
	return f, func() { s.CloseClientConnections(); s.Close() }
}

func (f *Fake) locked(fn func()) { f.mu.Lock(); defer f.mu.Unlock(); fn(); f.notify() }

// notify wakes every waiter. The caller holds the lock.
func (f *Fake) notify() { close(f.changed); f.changed = make(chan struct{}) }

// Auto sets whether starts, pauses and resumes finish at once.
func (f *Fake) Auto(run, pause, resume bool) {
	f.locked(func() { f.autoRun, f.autoPause, f.autoResume = run, pause, resume })
}

// SetMember gives the user a role. An unspecified role removes the user.
func (f *Fake) SetMember(org, user string, role v1.Role) {
	f.locked(func() {
		if f.members[org] == nil {
			f.members[org] = map[string]v1.Role{}
		}
		if role == 0 {
			delete(f.members[org], user)
		} else {
			f.members[org][user] = role
		}
	})
}

// SetProfiles replaces the DEV_SESSION runner profiles of the organization.
func (f *Fake) SetProfiles(org string, profiles ...*v1.DevSessionProfile) {
	f.locked(func() { f.profiles[org] = profiles })
}

// SetOutputChunkSize sets the byte limit for stdout and file response chunks.
func (f *Fake) SetOutputChunkSize(size int) {
	f.locked(func() { f.stdoutChunkSize, f.fileChunkSize = size, size })
}

// Profile returns an unlimited Linux profile.
func Profile(id string) *v1.DevSessionProfile {
	return &v1.DevSessionProfile{RunnerProfileId: id, Name: "linux", GuestOs: v1.GuestOs_GUEST_OS_LINUX, WorkspacePath: "/work",
		Resources: &v1.Resources{VcpuCount: 2, MemoryMib: 4096, DiskGib: 20}, IdleTtl: durationpb.New(time.Hour), MaxQueueWait: durationpb.New(time.Hour)}
}

// Before runs the hook in place of the named RPC when it returns an error.
func (f *Fake) Before(name string, hook func(context.Context, Call) error) {
	f.locked(func() { f.hooks[name] = hook })
}

// After runs the hook when the named RPC committed. Its error replaces the
// response, as a response that the caller loses does.
func (f *Fake) After(name string, hook func(Call) error) {
	f.locked(func() { f.after[name] = hook })
}

// OnBridge scripts the guest: it runs in its own goroutine for each exec
// that starts the bridge.
func (f *Fake) OnBridge(script func(*Guest, *Exec)) { f.locked(func() { f.bridge = script }) }

// Calls returns the received calls of the named RPCs, or of all.
func (f *Fake) Calls(names ...string) []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Call
	for _, c := range f.calls {
		if len(names) == 0 || slices.Contains(names, c.RPC) {
			out = append(out, c)
		}
	}
	return out
}

// Guests returns every dev session in creation order.
func (f *Fake) Guests() []*Guest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*Guest
	for _, id := range f.order {
		out = append(out, f.devs[id])
	}
	return out
}

func (f *Fake) begin(ctx context.Context, name string, header http.Header, org, dev string) (Call, error) {
	users := header.Values("Delino-Acting-User")
	c := Call{RPC: name, Org: org, Dev: dev}
	if header.Get("Authorization") != "Bearer "+Token || len(users) != 1 || users[0] == "" {
		return c, connect.NewError(connect.CodeUnauthenticated, errors.New("invalid delegated call"))
	}
	c.User = users[0]
	f.mu.Lock()
	f.calls = append(f.calls, c)
	hook := f.hooks[name]
	_, member := f.members[org][c.User]
	f.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, c); err != nil {
			return c, err
		}
	}
	if org != "" && !member {
		return c, connect.NewError(connect.CodeNotFound, errors.New("organization not found"))
	}
	return c, nil
}
func (f *Fake) end(c Call) error {
	f.mu.Lock()
	hook := f.after[c.RPC]
	f.mu.Unlock()
	if hook != nil {
		return hook(c)
	}
	return nil
}

func page[T any](items []T, size int32, token string, limit int) ([]T, string) {
	n := limit
	if size > 0 {
		n = min(n, int(size))
	}
	start, _ := strconv.Atoi(token)
	items = items[min(start, len(items)):]
	if len(items) > n {
		return items[:n], strconv.Itoa(start + n)
	}
	return items, ""
}

func (f *Fake) GetOrganization(ctx context.Context, r *connect.Request[v1.GetOrganizationRequest]) (*connect.Response[v1.GetOrganizationResponse], error) {
	c, err := f.begin(ctx, "GetOrganization", r.Header(), r.Msg.OrganizationId, "")
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return connect.NewResponse(&v1.GetOrganizationResponse{Organization: &v1.Organization{OrganizationId: c.Org, Name: "org", CallerRole: f.members[c.Org][c.User]}}), nil
}
func (f *Fake) ListOrganizations(ctx context.Context, r *connect.Request[v1.ListOrganizationsRequest]) (*connect.Response[v1.ListOrganizationsResponse], error) {
	c, err := f.begin(ctx, "ListOrganizations", r.Header(), "", "")
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var orgs []*v1.Organization
	for id, members := range f.members {
		if role, ok := members[c.User]; ok {
			orgs = append(orgs, &v1.Organization{OrganizationId: id, Name: "org", CallerRole: role})
		}
	}
	slices.SortFunc(orgs, func(a, b *v1.Organization) int { return strings.Compare(a.OrganizationId, b.OrganizationId) })
	orgs, next := page(orgs, r.Msg.PageSize, r.Msg.PageToken, f.maxPage)
	return connect.NewResponse(&v1.ListOrganizationsResponse{Organizations: orgs, NextPageToken: next}), nil
}
func (f *Fake) ListDevSessionProfiles(ctx context.Context, r *connect.Request[v1.ListDevSessionProfilesRequest]) (*connect.Response[v1.ListDevSessionProfilesResponse], error) {
	c, err := f.begin(ctx, "ListDevSessionProfiles", r.Header(), r.Msg.OrganizationId, "")
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	items, next := page(f.profiles[c.Org], r.Msg.PageSize, r.Msg.PageToken, f.maxPage)
	return connect.NewResponse(&v1.ListDevSessionProfilesResponse{Profiles: items, NextPageToken: next}), nil
}

func newID() string {
	id, err := uuidv7.NewString()
	if err != nil {
		panic(err)
	}
	return id
}

func (f *Fake) CreateDevSession(ctx context.Context, r *connect.Request[v1.CreateDevSessionRequest]) (*connect.Response[v1.CreateDevSessionResponse], error) {
	c, err := f.begin(ctx, "CreateDevSession", r.Header(), r.Msg.OrganizationId, "")
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	i := slices.IndexFunc(f.profiles[c.Org], func(p *v1.DevSessionProfile) bool { return p.RunnerProfileId == r.Msg.RunnerProfileId })
	if i < 0 {
		f.mu.Unlock()
		return nil, connect.NewError(connect.CodeNotFound, errors.New("runner profile not found"))
	}
	p := f.profiles[c.Org][i]
	g := &Guest{f: f, clientRequestID: r.Msg.ClientRequestId, files: map[string][]byte{}, execs: map[string]*Exec{}, dev: &v1.DevSession{
		DevSessionId: newID(), OrganizationId: c.Org, RunnerProfileId: p.RunnerProfileId, OwnerUserId: c.User, Label: r.Msg.Label,
		GuestOs: p.GuestOs, WorkspacePath: p.WorkspacePath, State: v1.RequestState_REQUEST_STATE_QUEUED, QueuedAt: timestamppb.Now()}}
	if f.autoRun {
		g.set(v1.RequestState_REQUEST_STATE_RUNNING)
	}
	f.devs[g.dev.DevSessionId] = g
	f.order = append(f.order, g.dev.DevSessionId)
	res := proto.CloneOf(g.dev)
	f.notify()
	f.mu.Unlock()
	if err := f.end(c); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.CreateDevSessionResponse{DevSession: res}), nil
}

// change applies fn to the dev session of the call under the lock.
func (f *Fake) change(ctx context.Context, name string, h http.Header, org, dev string, fn func(*Guest) error) (*v1.DevSession, error) {
	c, err := f.begin(ctx, name, h, org, dev)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	g := f.devs[dev]
	if g == nil || g.dev.OrganizationId != org {
		f.mu.Unlock()
		return nil, connect.NewError(connect.CodeNotFound, errors.New("dev session not found"))
	}
	if err := fn(g); err != nil {
		f.mu.Unlock()
		return nil, err
	}
	res := proto.CloneOf(g.dev)
	f.notify()
	f.mu.Unlock()
	return res, f.end(c)
}
func precondition() error {
	return connect.NewError(connect.CodeFailedPrecondition, errors.New("wrong dev session state"))
}

func (f *Fake) GetDevSession(ctx context.Context, r *connect.Request[v1.GetDevSessionRequest]) (*connect.Response[v1.GetDevSessionResponse], error) {
	d, err := f.change(ctx, "GetDevSession", r.Header(), r.Msg.OrganizationId, r.Msg.DevSessionId, func(*Guest) error { return nil })
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.GetDevSessionResponse{DevSession: d}), nil
}
func (f *Fake) ListDevSessions(ctx context.Context, r *connect.Request[v1.ListDevSessionsRequest]) (*connect.Response[v1.ListDevSessionsResponse], error) {
	c, err := f.begin(ctx, "ListDevSessions", r.Header(), r.Msg.OrganizationId, "")
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var all []*v1.DevSession
	for _, id := range slices.Backward(f.order) {
		d := f.devs[id].dev
		if d.OrganizationId != c.Org || r.Msg.GetOwnedByCaller() && d.OwnerUserId != c.User ||
			r.Msg.RunnerProfileId != "" && d.RunnerProfileId != r.Msg.RunnerProfileId || !r.Msg.IncludeEnded && terminal(d.State) {
			continue
		}
		all = append(all, proto.CloneOf(d))
	}
	all, next := page(all, r.Msg.PageSize, r.Msg.PageToken, f.maxPage)
	return connect.NewResponse(&v1.ListDevSessionsResponse{DevSessions: all, NextPageToken: next}), nil
}

func terminal(s v1.RequestState) bool {
	switch s {
	case v1.RequestState_REQUEST_STATE_ENDED, v1.RequestState_REQUEST_STATE_CANCELED, v1.RequestState_REQUEST_STATE_EXPIRED, v1.RequestState_REQUEST_STATE_FAILED:
		return true
	}
	return false
}

func (f *Fake) DeleteDevSession(ctx context.Context, r *connect.Request[v1.DeleteDevSessionRequest]) (*connect.Response[v1.DeleteDevSessionResponse], error) {
	d, err := f.change(ctx, "DeleteDevSession", r.Header(), r.Msg.OrganizationId, r.Msg.DevSessionId, func(g *Guest) error {
		if !terminal(g.dev.State) {
			g.end(v1.RequestState_REQUEST_STATE_ENDED, v1.RequestEndReason_REQUEST_END_REASON_SESSION_DELETED)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.DeleteDevSessionResponse{DevSession: d}), nil
}
func (f *Fake) PauseDevSession(ctx context.Context, r *connect.Request[v1.PauseDevSessionRequest]) (*connect.Response[v1.PauseDevSessionResponse], error) {
	d, err := f.change(ctx, "PauseDevSession", r.Header(), r.Msg.OrganizationId, r.Msg.DevSessionId, func(g *Guest) error {
		switch g.dev.State {
		case v1.RequestState_REQUEST_STATE_PAUSING, v1.RequestState_REQUEST_STATE_PAUSED:
		case v1.RequestState_REQUEST_STATE_RUNNING:
			g.set(v1.RequestState_REQUEST_STATE_PAUSING)
			if f.autoPause {
				g.set(v1.RequestState_REQUEST_STATE_PAUSED)
			}
		default:
			return precondition()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.PauseDevSessionResponse{DevSession: d}), nil
}
func (f *Fake) ResumeDevSession(ctx context.Context, r *connect.Request[v1.ResumeDevSessionRequest]) (*connect.Response[v1.ResumeDevSessionResponse], error) {
	d, err := f.change(ctx, "ResumeDevSession", r.Header(), r.Msg.OrganizationId, r.Msg.DevSessionId, func(g *Guest) error {
		switch g.dev.State {
		case v1.RequestState_REQUEST_STATE_RESUME_QUEUED, v1.RequestState_REQUEST_STATE_RESUMING, v1.RequestState_REQUEST_STATE_RUNNING:
		case v1.RequestState_REQUEST_STATE_PAUSED:
			g.set(v1.RequestState_REQUEST_STATE_RESUME_QUEUED)
			if f.autoResume {
				// The response still reports the queued resume, like SandRun.
				time.AfterFunc(20*time.Millisecond, func() {
					f.locked(func() {
						if g.dev.State == v1.RequestState_REQUEST_STATE_RESUME_QUEUED {
							g.set(v1.RequestState_REQUEST_STATE_RUNNING)
						}
					})
				})
			}
		default:
			return precondition()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ResumeDevSessionResponse{DevSession: d}), nil
}

// Workspace returns the workspace path of the first profile.
func (f *Fake) Workspace(org string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.profiles[org][0].WorkspacePath
}

// Rotate ends every open exec stream with an OK status.
func (f *Fake) Rotate() { f.locked(func() { f.rotation++ }) }

// SlowExecs makes the outcome of every exec and attach call take so long that
// SandRun sends a keepalive before it.
func (f *Fake) SlowExecs(slow bool) { f.locked(func() { f.slow = slow }) }

func (f *Fake) stall(send func(*v1.DevSessionExecEvent) error) error {
	f.mu.Lock()
	slow := f.slow
	f.mu.Unlock()
	if !slow {
		return nil
	}
	return send(&v1.DevSessionExecEvent{Event: &v1.DevSessionExecEvent_Keepalive{Keepalive: &v1.DevSessionExecKeepalive{}}})
}
