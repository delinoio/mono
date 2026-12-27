// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

// A small in-process control plane for the CLI tests, built on the
// generated ownsandv1connect handlers. Exec and file operations use the
// relay (the tests pass --transport relay); the SDK tests cover the
// peer-to-peer path.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/validate"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

func newID(t testing.TB) string {
	t.Helper()
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type fakeServer struct {
	t   testing.TB
	srv *httptest.Server
	org string
	sb  string
	dev string
	// labels are the labels of the sandbox that GetSandbox and ListSandboxes
	// return; a test sets them before it runs a command.
	labels map[string]string
	// listDeviceID is the device ID that ListSandboxes returns for its
	// sandbox; a test sets it to put a value in a rendered list column.
	listDeviceID string
	// nextPageToken overrides the default list token when set before a command.
	nextPageToken string
	mu            sync.Mutex
	auths         []string
	calls         []string
	files         map[string][]byte
	// readChunks records the offset and size of each FileChunk that the relay
	// ReadFile fake sent for a path, in order.
	readChunks map[string][]fakeReadChunk
	// readSnapshots holds the bytes that the first ReadFile request of each
	// read ID selected, as the guest helper's private snapshot does. Every
	// later call for the read ID is served from them, so a retry never sees a
	// replacement of the file.
	readSnapshots map[string][]byte
	// replacement captures the request, including optional field presence.
	replacement *ownsandv1.ReplaceDeviceLimitsRequest
	// legacyLimitsAPI ignores the preservation flag, as an older API does.
	legacyLimitsAPI bool
	deviceLimits    *ownsandv1.DeviceLimits
	creat           []*ownsandv1.CreateSandboxRequest
	// createState and createEndReason, when set before a command, are the state
	// and end reason of the CreateSandbox reply, as an idempotent replay of an
	// ended sandbox returns them. The default state is CREATING.
	createState     ownsandv1.SandboxState
	createEndReason ownsandv1.SandboxEndReason
	// getSandboxIDs are the sandbox IDs of the GetSandbox requests, in order.
	getSandboxIDs []string
	// listSandboxRequests are the ListSandboxes requests, in order.
	listSandboxRequests []*ownsandv1.ListSandboxesRequest
	// listOrgPageSizes are the page sizes of the ListOrganizations requests,
	// in order.
	listOrgPageSizes []int32
	// createOrgNames are the names of the CreateOrganization requests, in
	// order.
	createOrgNames []string
	// writeModes are the modes of the relay WriteFile finish requests, in
	// order; writes counts every relay WriteFile request.
	writeModes []uint32
	writes     int
	fileWrites map[string]*fakeRelayWrite
	// sandboxState is the state that GetSandbox returns; the default is
	// RUNNING. A PAUSED sandbox also rejects a relay Exec request.
	sandboxState ownsandv1.SandboxState
	// execIDs are the exec IDs of the relay Exec requests, in order.
	execIDs []string
	// execRequests are the relay Exec requests, in order.
	execRequests []*ownsandv1.ExecRequest
	// billing and usage are the BillingService state; usage is served only
	// while billing.linked is true. Only an owner sees billingAccountID in status.
	billing          *ownsandv1.OrganizationBilling
	billingAccountID string
	usage            *ownsandv1.GetBillingUsageResponse
	// reject, when set, is the error of CreateSandbox, AuthorizeRelay and
	// the relay RPCs, as billing enforcement returns it.
	reject error
	// relayArrived receives "exec" when a relay Exec request arrives and
	// "write-final" when the relay holds back the reply of a final WriteFile
	// request, so that a test cancels a command at a known point. The sends
	// never block.
	relayArrived chan string
	// authorizeHold, when set before a command, makes AuthorizeRelay report
	// "authorize" on relayArrived and then wait until the request ends, so the
	// command stays in data path routing and sends no relay request.
	authorizeHold bool
	// holdFinalReplyPath, when set before a command, makes the relay WriteFile
	// fake apply the final chunk for that path and then hold the reply until
	// the request ends, as a relay does when the acknowledgement is lost.
	holdFinalReplyPath string
	// readHold, when set before a command, makes the relay ReadFile fake hold
	// the response after the first FileChunk for hold.path until the test
	// releases it, the request ends, or holdReadTimeout passes.
	readHold *fakeReadHold
}

// holdReadTimeout bounds how long a held ReadFile response waits when the
// test never releases it and the request context never ends.
const holdReadTimeout = 10 * time.Second

// fakeReadHold gates one relay ReadFile response after its first chunk so
// that a test observes the bytes the receiver delivered while the sender is
// still mid-transfer.
type fakeReadHold struct {
	path string
	// held closes when the handler has sent the first chunk and waits.
	held chan struct{}
	// finished closes when the held handler returns.
	finished chan struct{}
	// release closes through Release to let the handler send the remaining
	// chunks.
	release     chan struct{}
	heldOnce    sync.Once
	releaseOnce sync.Once
}

func newFakeReadHold(path string) *fakeReadHold {
	return &fakeReadHold{
		path:     path,
		held:     make(chan struct{}),
		finished: make(chan struct{}),
		release:  make(chan struct{}),
	}
}

// Release lets the held handler continue; it is safe to call more than once.
func (h *fakeReadHold) Release() {
	h.releaseOnce.Do(func() { close(h.release) })
}

func newFakeServer(t testing.TB) *fakeServer {
	f := &fakeServer{
		t: t, org: newID(t), sb: newID(t), dev: newID(t),
		files:        map[string][]byte{},
		deviceLimits: &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 1, DiskGib: 1, VcpuOvercommitPercent: 150},
		fileWrites:   make(map[string]*fakeRelayWrite),
		relayArrived: make(chan string, 16),
	}
	mux := http.NewServeMux()
	mux.Handle(ownsandv1connect.NewOrganizationServiceHandler(&fakeOrg{f: f}))
	mux.Handle(ownsandv1connect.NewMemberServiceHandler(&fakeMember{f: f}))
	mux.Handle(ownsandv1connect.NewApiKeyServiceHandler(&fakeKeys{f: f}))
	mux.Handle(ownsandv1connect.NewDeviceServiceHandler(&fakeDevices{f: f}))
	mux.Handle(ownsandv1connect.NewSandboxServiceHandler(&fakeSandbox{f: f}))
	mux.Handle(ownsandv1connect.NewDataPathServiceHandler(&fakeDataPath{f: f}))
	mux.Handle(ownsandv1connect.NewRelayServiceHandler(&fakeRelay{f: f}))
	mux.Handle(ownsandv1connect.NewBillingServiceHandler(&fakeBilling{f: f}))
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		f.calls = append(f.calls, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
		f.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	f.srv = srv
	return f
}

func (f *fakeServer) setSandboxState(state ownsandv1.SandboxState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sandboxState = state
}

func (f *fakeServer) rejected() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reject
}

func (f *fakeServer) callNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeServer) createOrgNameList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.createOrgNames...)
}

func (f *fakeServer) lastAuth() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.auths) == 0 {
		return ""
	}
	return f.auths[len(f.auths)-1]
}

type fakeOrg struct {
	ownsandv1connect.UnimplementedOrganizationServiceHandler
	f *fakeServer
}

func (h *fakeOrg) ListOrganizations(_ context.Context, r *connect.Request[ownsandv1.ListOrganizationsRequest]) (*connect.Response[ownsandv1.ListOrganizationsResponse], error) {
	h.f.mu.Lock()
	h.f.listOrgPageSizes = append(h.f.listOrgPageSizes, r.Msg.GetPageSize())
	h.f.mu.Unlock()
	return connect.NewResponse(&ownsandv1.ListOrganizationsResponse{Organizations: []*ownsandv1.Organization{{OrganizationId: h.f.org, Name: "acme", CallerRole: ownsandv1.Role_ROLE_OWNER}}}), nil
}

func (h *fakeOrg) CreateOrganization(_ context.Context, r *connect.Request[ownsandv1.CreateOrganizationRequest]) (*connect.Response[ownsandv1.CreateOrganizationResponse], error) {
	h.f.mu.Lock()
	h.f.createOrgNames = append(h.f.createOrgNames, r.Msg.GetName())
	h.f.mu.Unlock()
	return connect.NewResponse(&ownsandv1.CreateOrganizationResponse{Organization: &ownsandv1.Organization{OrganizationId: h.f.org, Name: r.Msg.GetName(), CallerRole: ownsandv1.Role_ROLE_OWNER}}), nil
}

func (h *fakeOrg) GetOrganization(_ context.Context, r *connect.Request[ownsandv1.GetOrganizationRequest]) (*connect.Response[ownsandv1.GetOrganizationResponse], error) {
	return connect.NewResponse(&ownsandv1.GetOrganizationResponse{Organization: &ownsandv1.Organization{OrganizationId: r.Msg.GetOrganizationId(), Name: "acme"}}), nil
}

type fakeMember struct {
	ownsandv1connect.UnimplementedMemberServiceHandler
	f *fakeServer
}

func (h *fakeMember) CreateInvitation(_ context.Context, r *connect.Request[ownsandv1.CreateInvitationRequest]) (*connect.Response[ownsandv1.CreateInvitationResponse], error) {
	return connect.NewResponse(&ownsandv1.CreateInvitationResponse{
		Invitation:       &ownsandv1.Invitation{InvitationId: newID(h.f.t), OrganizationId: r.Msg.GetOrganizationId(), Role: r.Msg.GetRole(), SecretPrefix: "osi_abc"},
		InvitationSecret: "osi_abcdefsecret",
	}), nil
}

func (h *fakeMember) AcceptInvitation(_ context.Context, r *connect.Request[ownsandv1.AcceptInvitationRequest]) (*connect.Response[ownsandv1.AcceptInvitationResponse], error) {
	if r.Msg.GetInvitationSecret() != "osi_from_stdin" {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("unknown invitation"))
	}
	return connect.NewResponse(&ownsandv1.AcceptInvitationResponse{Organization: &ownsandv1.Organization{OrganizationId: h.f.org}}), nil
}

type fakeKeys struct {
	ownsandv1connect.UnimplementedApiKeyServiceHandler
	f *fakeServer
}

func (h *fakeKeys) CreateApiKey(_ context.Context, r *connect.Request[ownsandv1.CreateApiKeyRequest]) (*connect.Response[ownsandv1.CreateApiKeyResponse], error) {
	return connect.NewResponse(&ownsandv1.CreateApiKeyResponse{
		ApiKey:       &ownsandv1.ApiKey{ApiKeyId: newID(h.f.t), OrganizationId: r.Msg.GetOrganizationId(), Name: r.Msg.GetName(), KeyPrefix: "osk_new"},
		ApiKeySecret: "osk_newsecretvalue",
	}), nil
}

func (h *fakeKeys) ListApiKeys(context.Context, *connect.Request[ownsandv1.ListApiKeysRequest]) (*connect.Response[ownsandv1.ListApiKeysResponse], error) {
	return connect.NewResponse(&ownsandv1.ListApiKeysResponse{ApiKeys: []*ownsandv1.ApiKey{{ApiKeyId: newID(h.f.t), Name: "ci", State: ownsandv1.ApiKeyState_API_KEY_STATE_ACTIVE}}, NextPageToken: cmp.Or(h.f.nextPageToken, "next")}), nil
}

type fakeDevices struct {
	ownsandv1connect.UnimplementedDeviceServiceHandler
	f *fakeServer
}

func (h *fakeDevices) CreateEnrollmentToken(_ context.Context, r *connect.Request[ownsandv1.CreateEnrollmentTokenRequest]) (*connect.Response[ownsandv1.CreateEnrollmentTokenResponse], error) {
	return connect.NewResponse(&ownsandv1.CreateEnrollmentTokenResponse{
		Token:           &ownsandv1.EnrollmentToken{EnrollmentTokenId: newID(h.f.t), OrganizationId: r.Msg.GetOrganizationId(), TokenPrefix: "ose_abc"},
		EnrollmentToken: "ose_abcdefsecret",
	}), nil
}

func (h *fakeDevices) GetDevice(context.Context, *connect.Request[ownsandv1.GetDeviceRequest]) (*connect.Response[ownsandv1.GetDeviceResponse], error) {
	h.f.mu.Lock()
	limits := h.f.deviceLimits
	h.f.mu.Unlock()
	return connect.NewResponse(&ownsandv1.GetDeviceResponse{Device: h.deviceWithLimits(limits)}), nil
}

// ReplaceDeviceLimits is the only limits RPC that the fake implements, so a
// CLI that called the legacy UpdateDeviceLimits would fail with unimplemented.
func (h *fakeDevices) ReplaceDeviceLimits(_ context.Context, r *connect.Request[ownsandv1.ReplaceDeviceLimitsRequest]) (*connect.Response[ownsandv1.ReplaceDeviceLimitsResponse], error) {
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	h.f.replacement = r.Msg
	check := validate.ReplaceDeviceLimitsInput
	if h.f.legacyLimitsAPI {
		check = func(req *ownsandv1.ReplaceDeviceLimitsRequest) (*ownsandv1.DeviceLimits, error) {
			return validate.DeviceLimitsInput(req.GetLimits())
		}
	}
	limits, err := check(r.Msg)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	if !h.f.legacyLimitsAPI && r.Msg.GetPreserveVcpuOvercommit() {
		limits.VcpuOvercommitPercent = h.f.deviceLimits.GetVcpuOvercommitPercent()
		if err := validate.DeviceLimits(limits); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		}
	}
	h.f.deviceLimits = limits
	return connect.NewResponse(&ownsandv1.ReplaceDeviceLimitsResponse{Device: h.deviceWithLimits(limits)}), nil
}

func (h *fakeDevices) deviceWithLimits(limits *ownsandv1.DeviceLimits) *ownsandv1.Device {
	// The control plane derives the effective limit from the limits and caps
	// the int32 field at its largest value.
	exact := validate.EffectiveVCPULimit(limits)
	return &ownsandv1.Device{
		DeviceId:                h.f.dev,
		Limits:                  limits,
		EffectiveVcpuLimit:      int32(min(exact, math.MaxInt32)),
		EffectiveVcpuLimitCount: exact,
	}
}

type fakeSandbox struct {
	ownsandv1connect.UnimplementedSandboxServiceHandler
	f *fakeServer
}

func (h *fakeSandbox) CreateSandbox(_ context.Context, r *connect.Request[ownsandv1.CreateSandboxRequest]) (*connect.Response[ownsandv1.CreateSandboxResponse], error) {
	h.f.mu.Lock()
	h.f.creat = append(h.f.creat, r.Msg)
	reject := h.f.reject
	state := cmp.Or(h.f.createState, ownsandv1.SandboxState_SANDBOX_STATE_CREATING)
	endReason := h.f.createEndReason
	h.f.mu.Unlock()
	if reject != nil {
		return nil, reject
	}
	sb := &ownsandv1.Sandbox{SandboxId: h.f.sb, OrganizationId: r.Msg.GetOrganizationId(), State: state}
	if endReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
		sb.EndReason = &endReason
	}
	return connect.NewResponse(&ownsandv1.CreateSandboxResponse{Sandbox: sb}), nil
}

func (h *fakeSandbox) GetSandbox(_ context.Context, r *connect.Request[ownsandv1.GetSandboxRequest]) (*connect.Response[ownsandv1.GetSandboxResponse], error) {
	h.f.mu.Lock()
	h.f.getSandboxIDs = append(h.f.getSandboxIDs, r.Msg.GetSandboxId())
	state := cmp.Or(h.f.sandboxState, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	h.f.mu.Unlock()
	return connect.NewResponse(&ownsandv1.GetSandboxResponse{Sandbox: &ownsandv1.Sandbox{SandboxId: r.Msg.GetSandboxId(), OrganizationId: r.Msg.GetOrganizationId(), State: state, CreateTime: timestamppb.Now(), Labels: h.f.labels}}), nil
}

func (h *fakeSandbox) ListSandboxes(_ context.Context, r *connect.Request[ownsandv1.ListSandboxesRequest]) (*connect.Response[ownsandv1.ListSandboxesResponse], error) {
	h.f.mu.Lock()
	h.f.listSandboxRequests = append(h.f.listSandboxRequests, proto.Clone(r.Msg).(*ownsandv1.ListSandboxesRequest))
	h.f.mu.Unlock()
	return connect.NewResponse(&ownsandv1.ListSandboxesResponse{
		Sandboxes:     []*ownsandv1.Sandbox{{SandboxId: h.f.sb, OrganizationId: r.Msg.GetOrganizationId(), State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, DeviceId: h.f.listDeviceID, CreateTime: timestamppb.Now(), Labels: h.f.labels}},
		NextPageToken: cmp.Or(h.f.nextPageToken, "next"),
	}), nil
}

type fakeDataPath struct {
	ownsandv1connect.UnimplementedDataPathServiceHandler
	f *fakeServer
}

func (h *fakeDataPath) AuthorizeRelay(ctx context.Context, _ *connect.Request[ownsandv1.AuthorizeRelayRequest]) (*connect.Response[ownsandv1.AuthorizeRelayResponse], error) {
	if err := h.f.rejected(); err != nil {
		return nil, err
	}
	h.f.mu.Lock()
	hold := h.f.authorizeHold
	h.f.mu.Unlock()
	if hold {
		h.f.signalRelay("authorize")
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return connect.NewResponse(&ownsandv1.AuthorizeRelayResponse{GrantId: newID(h.f.t), ExpireTime: timestamppb.New(time.Now().Add(15 * time.Minute)), ExpiresIn: durationpb.New(15 * time.Minute)}), nil
}

type fakeRelay struct {
	ownsandv1connect.UnimplementedRelayServiceHandler
	f *fakeServer
}

// signalRelay reports an event on relayArrived without blocking.
func (f *fakeServer) signalRelay(event string) {
	select {
	case f.relayArrived <- event:
	default:
	}
}

func ev(e *ownsandv1.ExecEvent) *ownsandv1.ExecResponse { return &ownsandv1.ExecResponse{Event: e} }

func exited(code int64, timedOut bool) *ownsandv1.ExecEvent {
	return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: code}, TimedOut: timedOut}}}
}

func stdout(off int64, s string) *ownsandv1.ExecEvent {
	return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: off, Data: []byte(s)}}}
}

func stderr(off int64, s string) *ownsandv1.ExecEvent {
	return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stderr{Stderr: &ownsandv1.ExecOutput{Offset: off, Data: []byte(s)}}}
}

const (
	execFailureDiagnostic = "program missing\nline two\t日本語"
	execDeniedDiagnostic  = "request denied\r\nline two"
	verboseStderrMarker   = "guest-stderr-content"
	verboseStderrPayload  = verboseStderrMarker + "\xff\n"
)

// Exec runs scripted commands: command[0] selects the result.
func (h *fakeRelay) Exec(ctx context.Context, r *connect.Request[ownsandv1.ExecRequest], s *connect.ServerStream[ownsandv1.ExecResponse]) error {
	if r.Header().Get("Ownsand-Relay-Grant-Id") == "" {
		return connect.NewError(connect.CodeUnavailable, errors.New("no grant"))
	}
	h.f.mu.Lock()
	if h.f.sandboxState == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		h.f.mu.Unlock()
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("sandbox is paused"))
	}
	h.f.execIDs = append(h.f.execIDs, r.Msg.GetExecId())
	h.f.execRequests = append(h.f.execRequests, r.Msg)
	h.f.mu.Unlock()
	h.f.signalRelay("exec")
	cmd := r.Msg.GetCommand()
	switch cmd[0] {
	case "denied-control":
		return connect.NewError(connect.CodePermissionDenied, errors.New(execDeniedDiagnostic))
	case "denied":
		return connect.NewError(connect.CodePermissionDenied, errors.New("digest mismatch"))
	}
	events := []*ownsandv1.ExecEvent{
		{Event: &ownsandv1.ExecEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}},
	}
	// stall-unstarted holds the exec back before the started event, as a guest
	// that has not confirmed the start does.
	if cmd[0] != "stall-unstarted" {
		events = append(events, &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Started{Started: &ownsandv1.ExecStarted{ExecId: r.Msg.GetExecId()}}})
	}
	switch cmd[0] {
	case "echo":
		events = append(events, stdout(0, strings.Join(cmd[1:], " ")+"\n"),
			&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stderr{Stderr: &ownsandv1.ExecOutput{Offset: 0, Data: []byte("err\xff\n")}}},
			exited(0, false))
	case "echo-verbose":
		events = append(events, stdout(0, strings.Join(cmd[1:], " ")+"\n"),
			stderr(0, verboseStderrPayload), exited(0, false))
	case "exit3":
		events = append(events, exited(3, false))
	case "exit300":
		events = append(events, exited(300, false))
	case "sig9":
		events = append(events, &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_Signal{Signal: 9}}}})
	case "timeout":
		events = append(events, exited(143, true))
	case "fail-control":
		events = append(events, &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Failed{Failed: &ownsandv1.ExecFailed{Reason: ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND, Message: execFailureDiagnostic}}})
	case "fail":
		events = append(events, &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Failed{Failed: &ownsandv1.ExecFailed{Reason: ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND, Message: "not found"}}})
	case "ended":
		events = append(events, &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_SandboxEnded{SandboxEnded: &ownsandv1.ExecSandboxEnded{Reason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED}}})
	case "split":
		// Multibyte characters span chunk boundaries; stderr ends in the
		// middle of a character.
		events = append(events, stdout(0, "h\xc3"), stdout(2, "\xa9 \xe2\x82"), stdout(6, "\xac"),
			&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stderr{Stderr: &ownsandv1.ExecOutput{Offset: 0, Data: []byte("x\xe2")}}},
			exited(0, false))
	case "splitgap":
		// Bytes are lost after the start of a character.
		events = append(events, stdout(0, "a\xe2\x82"),
			&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_OutputTruncated{OutputTruncated: &ownsandv1.ExecOutputTruncated{StdoutOffset: 5}}},
			stdout(5, "\xacz"), exited(0, false))
	case "invalidutf8":
		events = append(events, stdout(0, "\xff\xfez\xff\xc3"), stderr(0, "\xff\xfe"),
			&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_OutputTruncated{OutputTruncated: &ownsandv1.ExecOutputTruncated{StdoutOffset: 8}}},
			stdout(8, "\xff\xc3"), stderr(2, "\xfds\xc3"), stderr(5, "\xa9\xc3"), exited(0, false))
	case "invalidutf8split":
		// The same byte spans, with more chunk boundaries and an implicit stdout gap.
		events = append(events, stdout(0, "\xff"), stderr(0, "\xff"), stdout(1, "\xfez"), stderr(1, "\xfe"),
			stdout(3, "\xff"), stdout(4, "\xc3"), stdout(8, "\xff"), stderr(2, "\xfds\xc3"),
			stderr(5, "\xa9"), stdout(9, "\xc3"), stderr(6, "\xc3"), exited(0, false))
	case "stall-partial":
		// Stdout ends in the middle of a character and the exec then stalls.
		events = append(events, stdout(0, "a\xe2\x82"))
	case "stall-complete":
		events = append(events, stdout(0, "ab"))
	case "big-stdout":
		// More output than a pipe holds, then the exec ends.
		events = append(events, stdout(0, "ok\n"))
		events = append(events, bigStdoutEvents(3, "")...)
		events = append(events, exited(0, false))
	case "stall-big-stdout":
		// The same output, and the exec then stalls.
		events = append(events, stdout(0, "ok\n"))
		events = append(events, bigStdoutEvents(3, "")...)
	case "stall-big-stdout-pending":
		// The first chunk ends in the middle of a character, and the chunk
		// that completes it carries more output than a pipe holds.
		events = append(events, stdout(0, "ok\xe2\x82"))
		events = append(events, bigStdoutEvents(4, "\xac")...)
	case "trunc":
		events = append(events, stdout(0, "ab"),
			&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_OutputTruncated{OutputTruncated: &ownsandv1.ExecOutputTruncated{StdoutOffset: 5}}},
			stdout(5, "z"), exited(0, false))
	case "truncboth":
		events = append(events, stdout(0, "ab"),
			&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stderr{Stderr: &ownsandv1.ExecOutput{Offset: 0, Data: []byte("abcd")}}},
			&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_OutputTruncated{OutputTruncated: &ownsandv1.ExecOutputTruncated{StdoutOffset: 5, StderrOffset: 8}}},
			stdout(5, "z"),
			&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stderr{Stderr: &ownsandv1.ExecOutput{Offset: 8, Data: []byte("z")}}},
			exited(0, false))
	}
	for _, e := range events {
		if err := s.Send(ev(e)); err != nil {
			return err
		}
	}
	if strings.HasPrefix(cmd[0], "stall-") {
		// Keep the exec running until the client ends the stream.
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

// fakeBigStdoutSize is larger than the pipe capacity of Linux (64 KiB) and
// macOS (up to 64 KiB), so writing it to a pipe that nobody reads blocks.
const fakeBigStdoutSize = 1 << 20

// bigStdoutEvents returns stdout events from offset that carry prefix and
// then fakeBigStdoutSize bytes of "x" in chunks. The prefix is part of the
// first chunk.
func bigStdoutEvents(offset int64, prefix string) []*ownsandv1.ExecEvent {
	const chunk = 256 << 10
	var events []*ownsandv1.ExecEvent
	for sent := 0; sent < fakeBigStdoutSize; sent += chunk {
		data := prefix + strings.Repeat("x", chunk)
		prefix = ""
		events = append(events, stdout(offset, data))
		offset += int64(len(data))
	}
	return events
}

// fakeReadChunk is the offset and size of one FileChunk the relay fake sent.
type fakeReadChunk struct {
	offset int64
	size   int
}

func (h *fakeRelay) ReadFile(ctx context.Context, r *connect.Request[ownsandv1.ReadFileRequest], s *connect.ServerStream[ownsandv1.ReadFileResponse]) error {
	failAfterChunk := r.Msg.GetPath() == "/tmp/fail-after-chunk"
	readID := r.Msg.GetReadId()
	h.f.mu.Lock()
	hold := h.f.readHold
	if hold != nil && hold.path != r.Msg.GetPath() {
		hold = nil
	}
	data, ok := h.f.readSnapshots[readID]
	if !ok {
		data, ok = h.f.files[r.Msg.GetPath()]
		if failAfterChunk {
			data, ok = []byte("partial contents"), true
		}
		if ok && readID != "" {
			// The first call for a read ID selects the bytes; a retry is
			// served from them even after another operation replaces the file.
			if h.f.readSnapshots == nil {
				h.f.readSnapshots = map[string][]byte{}
			}
			h.f.readSnapshots[readID] = bytes.Clone(data)
		}
	}
	h.f.mu.Unlock()
	if !ok {
		return connect.NewError(connect.CodeNotFound, errors.New("no such file"))
	}
	// An offset beyond the snapshot size is a range error, as the guest helper
	// reports it; an offset equal to the size completes without a chunk.
	start := r.Msg.GetOffset()
	if start < 0 || start > int64(len(data)) {
		return connect.NewError(connect.CodeOutOfRange, errors.New("offset beyond the end of the file"))
	}
	send := func(e *ownsandv1.FileReadEvent) error {
		return s.Send(&ownsandv1.ReadFileResponse{Event: e})
	}
	if err := send(&ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}}); err != nil {
		return err
	}
	if hold != nil {
		defer close(hold.finished)
	}
	// Send chunks of at most datapath.MaxFileChunkSize with continuous
	// offsets, as the file transfer contract requires. A zero-byte file sends
	// no chunk.
	for offset := int(start); offset < len(data); {
		n := min(len(data)-offset, datapath.MaxFileChunkSize)
		h.f.mu.Lock()
		if h.f.readChunks == nil {
			h.f.readChunks = map[string][]fakeReadChunk{}
		}
		h.f.readChunks[r.Msg.GetPath()] = append(h.f.readChunks[r.Msg.GetPath()], fakeReadChunk{offset: int64(offset), size: n})
		h.f.mu.Unlock()
		if err := send(&ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Chunk{Chunk: &ownsandv1.FileChunk{Offset: int64(offset), Data: data[offset : offset+n]}}}); err != nil {
			return err
		}
		offset += n
		if hold != nil && offset < len(data) {
			hold.heldOnce.Do(func() { close(hold.held) })
			select {
			case <-hold.release:
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(holdReadTimeout):
				return connect.NewError(connect.CodeDeadlineExceeded, errors.New("fixture read hold was not released"))
			}
		}
	}
	if failAfterChunk {
		return connect.NewError(connect.CodeAborted, errors.New("fixture failed after chunk"))
	}
	return s.Send(&ownsandv1.ReadFileResponse{Event: &ownsandv1.FileReadEvent{
		Event: &ownsandv1.FileReadEvent_End{End: &ownsandv1.FileReadEnd{SizeBytes: int64(len(data))}},
	}})
}

// fakeRelayWrite holds staging and the finish result under fakeServer.mu.
type fakeRelayWrite struct {
	path string
	// Map only received bytes so sparse offsets do not determine allocation size.
	data         map[int64]byte
	end          int64
	result       *ownsandv1.WriteFileResponse
	finishMode   uint32
	finishDigest [sha256.Size]byte
}

func (h *fakeRelay) WriteFile(ctx context.Context, r *connect.Request[ownsandv1.WriteFileRequest]) (*connect.Response[ownsandv1.WriteFileResponse], error) {
	resp, err := h.writeFile(r)
	if err == nil && resp.Msg.GetFinished() && h.holdsFinalReply(r.Msg.GetWriteId()) {
		// The final chunk is applied and the file is published; the reply
		// stays back until the client ends the request.
		h.f.signalRelay("write-final")
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return resp, err
}

// holdsFinalReply reports whether the test asked to hold the reply of the
// final request of the write with this ID.
func (h *fakeRelay) holdsFinalReply(writeID string) bool {
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	write := h.f.fileWrites[writeID]
	return write != nil && h.f.holdFinalReplyPath != "" && write.path == h.f.holdFinalReplyPath
}

func (h *fakeRelay) writeFile(r *connect.Request[ownsandv1.WriteFileRequest]) (*connect.Response[ownsandv1.WriteFileResponse], error) {
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	h.f.writes++
	req := r.Msg
	fin := req.GetFinish()
	if fin != nil {
		h.f.writeModes = append(h.f.writeModes, fin.GetMode())
	}
	id, path, offset, data := req.GetWriteId(), req.GetPath(), req.GetOffset(), req.GetData()
	length := int64(len(data))
	if offset < 0 || offset > math.MaxInt64-length {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid chunk offset"))
	}
	// Mirror the production validators: reject before any write state exists
	// so an oversized chunk is neither staged nor published.
	if length > datapath.MaxFileChunkSize {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("chunk exceeds the maximum file chunk size"))
	}
	write := h.f.fileWrites[id]
	if write == nil {
		if path == "" {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("first write request requires a path"))
		}
		write = &fakeRelayWrite{path: path, data: make(map[int64]byte)}
		h.f.fileWrites[id] = write
	} else if path != "" && path != write.path {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("write ID is bound to another path"))
	}
	if result := write.result; result != nil {
		if fin == nil || fin.GetSizeBytes() != result.GetSizeBytes() || fin.GetMode() != write.finishMode ||
			offset != result.GetOffset() || length != result.GetLength() || sha256.Sum256(data) != write.finishDigest {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("write already finished with different fields"))
		}
		return connect.NewResponse(proto.CloneOf(result)), nil
	}
	if err := write.stage(offset, data); err != nil {
		return nil, err
	}
	res := &ownsandv1.WriteFileResponse{WriteId: id, Offset: offset, Length: length}
	if fin == nil {
		return connect.NewResponse(res), nil
	}
	size := fin.GetSizeBytes()
	// Each covered offset contributes one byte. The count and largest end
	// together rule out both gaps and bytes beyond the declared size.
	if size != int64(len(write.data)) || size != write.end {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("written ranges do not cover exactly [0, size_bytes)"))
	}
	published := make([]byte, len(write.data))
	for offset, b := range write.data {
		published[offset] = b
	}
	h.f.files[write.path] = published
	write.data = nil
	res.Finished, res.SizeBytes = true, size
	write.result = proto.CloneOf(res)
	write.finishMode, write.finishDigest = fin.GetMode(), sha256.Sum256(data)
	return connect.NewResponse(res), nil
}

func (w *fakeRelayWrite) stage(offset int64, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	for i, b := range data {
		if existing, ok := w.data[offset+int64(i)]; ok && existing != b {
			return connect.NewError(connect.CodeFailedPrecondition, errors.New("chunk overlaps written bytes with different content"))
		}
	}
	for i, b := range data {
		w.data[offset+int64(i)] = b
	}
	w.end = max(w.end, offset+int64(len(data)))
	return nil
}
