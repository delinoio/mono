// SPDX-License-Identifier: Apache-2.0

// Package sandruntest is an in-memory fake of sandrun-api for tests of programs
// that use the SandRun Go SDK. It serves every public service of
// delino.sandrun.v1 over an httptest server; services and RPCs that tests do
// not need return unimplemented.
//
// The fake guest of a dev session is the local machine: an exec runs the
// command as a local process, and file operations read and write local
// paths. A dev session profile therefore uses a local absolute directory
// as its workspace path, and sync and download tests run the SDK's guest
// commands with the local sh and tar. It is a test fake, not a sandbox:
// never point it at directories that a test does not own.
package sandruntest

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// Default credentials of a new Server.
const (
	DefaultAccessToken = "test-access-token"
	DefaultAPIKey      = "sandrun_test-personal-api-key"
	DefaultUserID      = "user-1"
)

// CredentialKind is the kind of the credential of a request.
type CredentialKind int

const (
	CredentialNone CredentialKind = iota
	CredentialAccessToken
	CredentialAPIKey
)

// Server is a fake sandrun-api. Configure the exported fields before the
// first request; they are not synchronized.
type Server struct {
	// URL is the origin of the server, for example http://127.0.0.1:1234.
	URL string
	// AccessToken is the accepted Logto access token. APIKey is the
	// built-in fixture key. Active, unexpired keys issued by ApiKeyService
	// also work on DevSessionService in the organization that issued them.
	AccessToken string
	APIKey      string
	// UserID is the user associated with all accepted credentials.
	UserID string
	// AllowWindowsGuests lets CreateDevSession create a session from a WINDOWS
	// profile, so tests can exercise Windows guest behavior. The default,
	// false, rejects the profile with failed_precondition, as sandrun-api does.
	AllowWindowsGuests bool
	// ExecStreamEventLimit ends every exec and attach stream with an OK
	// status after this many events, like the 14-minute limit of sandrun-api.
	// Zero means no limit.
	ExecStreamEventLimit int
	// OutputKeepBytes keeps only the last bytes of each exec output stream,
	// like the 8 MiB of the OwnSand agent. Zero keeps everything.
	OutputKeepBytes int
	// NewSessionState is the state of a new dev session. Zero means
	// RUNNING.
	NewSessionState sandrunv1.RequestState
	// PromoteAfterGets moves a QUEUED or STARTING dev session to RUNNING
	// after this many GetDevSession calls for it. Zero never promotes.
	PromoteAfterGets int
	// PauseSettleAfterGets is the number of GetDevSession calls after which a
	// PAUSING dev session is PAUSED, and a RESUME_QUEUED or RESUMING one is
	// RUNNING. The fake counts the calls since PauseDevSession or
	// ResumeDevSession. Zero settles at the first call, so that a caller that
	// polls sees both states. A negative value never settles; use
	// SetSessionState then.
	PauseSettleAfterGets int
	// BeforeExec, when set, is called with a copy of the ExecDevSession
	// request after request validation and before exec admission.
	// Tests use it to change the guest between the commands of a sync, for
	// example to act as another client.
	BeforeExec func(*sandrunv1.ExecDevSessionRequest)
	// ReadStreamChunkLimit ends every ReadDevSessionFile stream with an OK
	// status and no end message after this many chunks, like the stream
	// limit of sandrun-api. Zero means no limit.
	ReadStreamChunkLimit int
	// WatchEventLimit ends every WatchQueue stream with an OK status after
	// this many events. Zero means no limit (the stream ends with the
	// request).
	WatchEventLimit int

	srv      *httptest.Server
	mu       sync.Mutex
	faults   map[string][]error
	calls    map[string]int
	lastCred atomic.Int32
	nextID   atomic.Int64

	orgs            []*sandrunv1.Organization
	members         map[string][]*sandrunv1.Member
	profiles        []*sandrunv1.RunnerProfile
	sessions        []*devSessionRecord
	sessionGets     map[string]int
	sessionExecs    map[string]*sessionExecs
	apiKeys         []*sandrunv1.ApiKey
	apiKeyIDs       map[string]string // issued secret to api_key_id
	requests        []*sandrunv1.Request
	runners         []*sandrunv1.Runner
	devices         []*sandrunv1.DeviceCapacity
	links           map[string]*sandrunv1.OwnSandLink
	linkKeys        map[string]string
	integrationReqs []*sandrunv1.CreateAgentIntegrationRequest
	integration     []*sandrunv1.AgentIntegration
	queueByOrg      map[string]*watchQueue
	watchDone       chan struct{}
	unscopedQueue   watchQueue

	guest *guest
}

// New starts a fake server. Call Close when the test ends.
func New() *Server {
	s := &Server{
		AccessToken:   DefaultAccessToken,
		APIKey:        DefaultAPIKey,
		UserID:        DefaultUserID,
		faults:        map[string][]error{},
		calls:         map[string]int{},
		members:       map[string][]*sandrunv1.Member{},
		sessionGets:   map[string]int{},
		sessionExecs:  map[string]*sessionExecs{},
		apiKeyIDs:     map[string]string{},
		links:         map[string]*sandrunv1.OwnSandLink{},
		queueByOrg:    map[string]*watchQueue{},
		watchDone:     make(chan struct{}),
		unscopedQueue: watchQueue{ready: make(chan struct{})},
	}
	s.guest = newGuest(s)
	opts := connect.WithInterceptors(&interceptor{s: s})
	mux := http.NewServeMux()
	mux.Handle(sandrunv1connect.NewOrganizationServiceHandler(&orgService{s: s}, opts))
	mux.Handle(sandrunv1connect.NewMemberServiceHandler(&memberService{s: s}, opts))
	mux.Handle(sandrunv1connect.NewOwnSandLinkServiceHandler(&linkService{s: s}, opts))
	mux.Handle(sandrunv1connect.NewGitHubServiceHandler(&gitHubService{s: s}, opts))
	mux.Handle(sandrunv1connect.NewAgentIntegrationServiceHandler(&integrationService{s: s}, opts))
	mux.Handle(sandrunv1connect.NewRunnerProfileServiceHandler(&profileService{s: s}, opts))
	mux.Handle(sandrunv1connect.NewWorkServiceHandler(&workService{s: s}, opts))
	mux.Handle(sandrunv1connect.NewApiKeyServiceHandler(&apiKeyService{s: s}, opts))
	mux.Handle(sandrunv1connect.NewAuditServiceHandler(&sandrunv1connect.UnimplementedAuditServiceHandler{}, opts))
	mux.Handle(sandrunv1connect.NewDevSessionServiceHandler(&devSessionService{s: s}, opts))
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	s.srv = srv
	s.URL = srv.URL
	return s
}

// Close stops the server and kills the running exec processes.
func (s *Server) Close() {
	s.mu.Lock()
	if s.queueByOrg != nil {
		s.queueByOrg = nil
		s.unscopedQueue = watchQueue{}
		close(s.watchDone)
	}
	s.mu.Unlock()

	s.guest.close()
	s.srv.CloseClientConnections()
	s.srv.Close()
}

// Fail makes the next calls of a procedure (for example
// "/delino.sandrun.v1.DevSessionService/GetDevSession") fail with errs, one
// error per call.
func (s *Server) Fail(procedure string, errs ...error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults[procedure] = append(s.faults[procedure], errs...)
}

// Calls returns how often a procedure was called.
func (s *Server) Calls(procedure string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[procedure]
}

// LastCredential returns the credential kind of the last request.
func (s *Server) LastCredential() CredentialKind { return CredentialKind(s.lastCred.Load()) }

// newID returns a new UUID v7.
func (s *Server) newID() string {
	id, err := uuidv7.NewString()
	if err != nil {
		panic(err)
	}
	return id
}

// apiKeyOrganization returns the scope of a valid personal API key. The
// configured fixture key has no organization scope.
func (s *Server) apiKeyOrganization(token string) (string, bool) {
	if token == s.APIKey && strings.HasPrefix(token, apiKeyPrefix) {
		return "", true
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.apiKeyIDs[token]
	if !ok {
		return "", false
	}
	for _, key := range s.apiKeys {
		if key.GetApiKeyId() != id || key.GetState() != sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE {
			continue
		}
		if expiresAt := key.GetExpiresAt(); expiresAt != nil && !time.Now().Before(expiresAt.AsTime()) {
			return "", false
		}
		return key.GetOrganizationId(), true
	}
	return "", false
}

// interceptor checks credentials and injects faults.
type interceptor struct{ s *Server }

func (i *interceptor) check(procedure string, h http.Header) (string, error) {
	s := i.s
	s.mu.Lock()
	s.calls[procedure]++
	var fault error
	if f := s.faults[procedure]; len(f) > 0 {
		fault, s.faults[procedure] = f[0], f[1:]
	}
	s.mu.Unlock()
	tok, ok := strings.CutPrefix(h.Get("Authorization"), "Bearer ")
	if !ok || tok == "" {
		s.lastCred.Store(int32(CredentialNone))
		return "", connect.NewError(connect.CodeUnauthenticated, errors.New("missing credential"))
	}
	if tok == s.AccessToken {
		s.lastCred.Store(int32(CredentialAccessToken))
		return "", fault
	}
	org, ok := s.apiKeyOrganization(tok)
	if !ok {
		s.lastCred.Store(int32(CredentialNone))
		return "", connect.NewError(connect.CodeUnauthenticated, errors.New("invalid credential"))
	}
	s.lastCred.Store(int32(CredentialAPIKey))
	if !strings.HasPrefix(procedure, "/"+sandrunv1connect.DevSessionServiceName+"/") {
		return "", connect.NewError(connect.CodePermissionDenied, errors.New("a personal API key is accepted only on DevSessionService"))
	}
	return org, fault
}

func checkAPIKeyOrganization(org string, msg any) error {
	if org == "" {
		return nil
	}
	req, ok := msg.(interface{ GetOrganizationId() string })
	if !ok {
		return notFound("organization")
	}
	id, err := normalizeOrganizationID(req.GetOrganizationId())
	if err != nil {
		return err
	}
	if id != org {
		return notFound("organization")
	}
	return nil
}

func (i *interceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		org, err := i.check(req.Spec().Procedure, req.Header())
		if err != nil {
			return nil, err
		}
		if err := checkAPIKeyOrganization(org, req.Any()); err != nil {
			return nil, err
		}
		return next(ctx, req)
	}
}

func (i *interceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (i *interceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		org, err := i.check(conn.Spec().Procedure, conn.RequestHeader())
		if err != nil {
			return err
		}
		if org != "" {
			conn = &apiKeyOrganizationConn{StreamingHandlerConn: conn, organization: org}
		}
		return next(ctx, conn)
	}
}

type apiKeyOrganizationConn struct {
	connect.StreamingHandlerConn
	organization string
}

func (c *apiKeyOrganizationConn) Receive(msg any) error {
	if err := c.StreamingHandlerConn.Receive(msg); err != nil {
		return err
	}
	return checkAPIKeyOrganization(c.organization, msg)
}

func listPageSize(size int32) (int, error) {
	switch {
	case size < 0:
		return 0, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid page_size: must not be negative"))
	case size == 0:
		return 50, nil
	default:
		return min(int(size), 200), nil
	}
}

// page returns one page of items with an opaque offset token.
func page[T any](items []T, size int32, token string) ([]T, string, error) {
	limit, err := listPageSize(size)
	if err != nil {
		return nil, "", err
	}
	start := 0
	if token != "" {
		n, err := strconv.Atoi(token)
		if err != nil || n < 0 || n > len(items) {
			return nil, "", connect.NewError(connect.CodeInvalidArgument, errors.New("invalid page token"))
		}
		start = n
	}
	end := min(start+limit, len(items))
	next := ""
	if end < len(items) {
		next = strconv.Itoa(end)
	}
	return items[start:end], next, nil
}

// pageByID returns one page of items in ascending ID order. Its opaque token
// names the last returned ID, so a deletion between two calls does not shift
// the items that follow. The next token is empty when no items remain. It
// sorts items in place.
func pageByID[T any](items []T, id func(T) string, size int32, token string) ([]T, string, error) {
	limit, err := listPageSize(size)
	if err != nil {
		return nil, "", err
	}
	after := ""
	if token != "" {
		raw, decodeErr := base64.RawURLEncoding.DecodeString(token)
		last, parseErr := uuidv7.Parse(string(raw))
		if decodeErr != nil || parseErr != nil {
			return nil, "", connect.NewError(connect.CodeInvalidArgument, errors.New("invalid page token"))
		}
		after = last.String()
	}
	slices.SortFunc(items, func(a, b T) int { return cmp.Compare(id(a), id(b)) })
	start := sort.Search(len(items), func(i int) bool { return id(items[i]) > after })
	end := min(start+limit, len(items))
	next := ""
	if end < len(items) {
		next = base64.RawURLEncoding.EncodeToString([]byte(id(items[end-1])))
	}
	return items[start:end], next, nil
}

func notFound(what string) error {
	return connect.NewError(connect.CodeNotFound, fmt.Errorf("%s not found", what))
}

// requireOrg returns the organization or not_found.
func (s *Server) requireOrg(id string) (*sandrunv1.Organization, error) {
	for _, o := range s.orgs {
		if o.GetOrganizationId() == id {
			return o, nil
		}
	}
	return nil, notFound("organization")
}

// cloneMessages deep-copies every message of a stored history so that callers
// cannot mutate the fake's state through a returned slice. A nil or empty input
// keeps its nil or empty form. The caller holds the mutex that guards history.
func cloneMessages[M proto.Message](history []M) []M {
	if history == nil {
		return nil
	}
	out := make([]M, len(history))
	for i, m := range history {
		out[i] = proto.CloneOf(m)
	}
	return out
}
