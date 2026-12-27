// SPDX-License-Identifier: FSL-1.1-ALv2

// Package sandrun calls the public SandRun API on behalf of SandCrew users.
package sandrun

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	rpc "github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/internal/connectcode"
)

// ActingUserHeader names the user that SandRun authorizes for the call.
const ActingUserHeader = "Delino-Acting-User"

const (
	unaryDeadline = 30 * time.Second
	// SandRun sends a keepalive at least every 60 seconds on an exec stream,
	// so a stream that stays silent for longer lost its connection.
	streamSilence = 150 * time.Second
	maxMessage    = 8 << 20
)

// ExecStream is the event stream of one exec. Next returns io.EOF when the
// stream ends with an OK status, also when SandRun rotates it.
type ExecStream interface {
	Next() (*sandrunv1.DevSessionExecEvent, error)
	Close()
}

// FileStream is the event stream of one file read, with the same end rule.
type FileStream interface {
	Next() (*sandrunv1.ReadDevSessionFileResponse, error)
	Close()
}

// API is the part of SandRun that SandCrew uses. The user of each call is the
// acting user: the caller of the public RPC, or the owner of the session for
// background work. Errors carry the Connect code of SandRun.
type API interface {
	ListOrganizations(ctx context.Context, user string, req *sandrunv1.ListOrganizationsRequest) (*sandrunv1.ListOrganizationsResponse, error)
	GetOrganization(ctx context.Context, user, org string) (*sandrunv1.Organization, error)
	ListDevSessionProfiles(ctx context.Context, user string, req *sandrunv1.ListDevSessionProfilesRequest) (*sandrunv1.ListDevSessionProfilesResponse, error)
	CreateDevSession(ctx context.Context, user string, req *sandrunv1.CreateDevSessionRequest) (*sandrunv1.DevSession, error)
	GetDevSession(ctx context.Context, user, org, dev string) (*sandrunv1.DevSession, error)
	ListDevSessions(ctx context.Context, user string, req *sandrunv1.ListDevSessionsRequest) (*sandrunv1.ListDevSessionsResponse, error)
	DeleteDevSession(ctx context.Context, user, org, dev string) (*sandrunv1.DevSession, error)
	PauseDevSession(ctx context.Context, user, org, dev string) (*sandrunv1.DevSession, error)
	ResumeDevSession(ctx context.Context, user, org, dev string) (*sandrunv1.DevSession, error)
	ExecDevSession(ctx context.Context, user string, req *sandrunv1.ExecDevSessionRequest) (ExecStream, error)
	AttachDevSessionExec(ctx context.Context, user string, req *sandrunv1.AttachDevSessionExecRequest) (ExecStream, error)
	ReadDevSessionFile(ctx context.Context, user string, req *sandrunv1.ReadDevSessionFileRequest) (FileStream, error)
	WriteDevSessionFile(ctx context.Context, user string, req *sandrunv1.WriteDevSessionFileRequest) (*sandrunv1.WriteDevSessionFileResponse, error)
}

// TokenSource returns the machine-to-machine access token.
type TokenSource interface {
	Token(context.Context) (string, error)
}

// Client is the Connect client of API.
type Client struct {
	tokens TokenSource
	orgs   rpc.OrganizationServiceClient
	devs   rpc.DevSessionServiceClient
	log    *slog.Logger
}

var _ API = (*Client)(nil)

// New returns a client of the SandRun API at origin.
func New(origin string, tokens TokenSource, httpClient *http.Client, log *slog.Logger) *Client {
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	// A redirect would send the machine token to another location.
	c := *httpClient
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	limit := connect.WithReadMaxBytes(maxMessage)
	return &Client{tokens: tokens, log: log,
		orgs: rpc.NewOrganizationServiceClient(&c, origin, limit),
		devs: rpc.NewDevSessionServiceClient(&c, origin, limit)}
}

// call holds the metadata of one log record. It never holds request content.
type call struct {
	name, user, org, dev, exec string
	start                      time.Time
}

func (c *Client) done(ctx context.Context, k call, err error) {
	attrs := []slog.Attr{
		slog.String("rpc", k.name), slog.String("code", connectcode.Name(err)),
		slog.Int64("duration_ms", time.Since(k.start).Milliseconds()), slog.String("user_id", k.user),
	}
	if k.org != "" {
		attrs = append(attrs, slog.String("organization_id", k.org))
	}
	if k.dev != "" {
		attrs = append(attrs, slog.String("dev_session_id", k.dev))
	}
	if k.exec != "" {
		attrs = append(attrs, slog.String("exec_id", k.exec))
	}
	c.log.LogAttrs(context.WithoutCancel(ctx), slog.LevelInfo, "sandrun_call", attrs...)
}

// Code returns the Connect code of err. A bare context error keeps its code.
func Code(err error) connect.Code { return connectcode.Of(err) }

type originKey struct{}

func WithOrigin(ctx context.Context, client string) context.Context {
	return context.WithValue(ctx, originKey{}, client)
}

func Origin(ctx context.Context) string {
	client, _ := ctx.Value(originKey{}).(string)
	return client
}

func (c *Client) authorize(ctx context.Context, header http.Header, user string) error {
	token, err := c.tokens.Token(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return connect.NewError(connect.CodeUnavailable, errors.New("SandRun authentication is unavailable"))
	}
	header.Set("Authorization", "Bearer "+token)
	header.Set(ActingUserHeader, user)
	if origin := Origin(ctx); origin != "" {
		header.Set("Delino-Origin-Client", origin)
	}
	return nil
}

func unary[Req, Res any](ctx context.Context, c *Client, k call, msg *Req, do func(context.Context, *connect.Request[Req]) (*connect.Response[Res], error)) (*Res, error) {
	k.start = time.Now()
	ctx, cancel := context.WithTimeout(ctx, unaryDeadline)
	defer cancel()
	req := connect.NewRequest(msg)
	err := c.authorize(ctx, req.Header(), k.user)
	var res *connect.Response[Res]
	if err == nil {
		res, err = do(ctx, req)
	}
	c.done(ctx, k, err)
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

// present rejects a response without its message, which is not an answer.
func present[T any](v *T, err error) (*T, error) {
	if err == nil && v == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("SandRun returned an empty response"))
	}
	return v, err
}

func (c *Client) ListOrganizations(ctx context.Context, user string, req *sandrunv1.ListOrganizationsRequest) (*sandrunv1.ListOrganizationsResponse, error) {
	return unary(ctx, c, call{name: "ListOrganizations", user: user}, req, c.orgs.ListOrganizations)
}
func (c *Client) GetOrganization(ctx context.Context, user, org string) (*sandrunv1.Organization, error) {
	res, err := unary(ctx, c, call{name: "GetOrganization", user: user, org: org}, &sandrunv1.GetOrganizationRequest{OrganizationId: org}, c.orgs.GetOrganization)
	return present(res.GetOrganization(), err)
}
func (c *Client) ListDevSessionProfiles(ctx context.Context, user string, req *sandrunv1.ListDevSessionProfilesRequest) (*sandrunv1.ListDevSessionProfilesResponse, error) {
	return unary(ctx, c, call{name: "ListDevSessionProfiles", user: user, org: req.OrganizationId}, req, c.devs.ListDevSessionProfiles)
}
func (c *Client) CreateDevSession(ctx context.Context, user string, req *sandrunv1.CreateDevSessionRequest) (*sandrunv1.DevSession, error) {
	res, err := unary(ctx, c, call{name: "CreateDevSession", user: user, org: req.OrganizationId}, req, c.devs.CreateDevSession)
	return present(res.GetDevSession(), err)
}
func (c *Client) GetDevSession(ctx context.Context, user, org, dev string) (*sandrunv1.DevSession, error) {
	res, err := unary(ctx, c, call{name: "GetDevSession", user: user, org: org, dev: dev}, &sandrunv1.GetDevSessionRequest{OrganizationId: org, DevSessionId: dev}, c.devs.GetDevSession)
	return present(res.GetDevSession(), err)
}
func (c *Client) ListDevSessions(ctx context.Context, user string, req *sandrunv1.ListDevSessionsRequest) (*sandrunv1.ListDevSessionsResponse, error) {
	return unary(ctx, c, call{name: "ListDevSessions", user: user, org: req.OrganizationId}, req, c.devs.ListDevSessions)
}
func (c *Client) DeleteDevSession(ctx context.Context, user, org, dev string) (*sandrunv1.DevSession, error) {
	res, err := unary(ctx, c, call{name: "DeleteDevSession", user: user, org: org, dev: dev}, &sandrunv1.DeleteDevSessionRequest{OrganizationId: org, DevSessionId: dev}, c.devs.DeleteDevSession)
	return present(res.GetDevSession(), err)
}
func (c *Client) PauseDevSession(ctx context.Context, user, org, dev string) (*sandrunv1.DevSession, error) {
	res, err := unary(ctx, c, call{name: "PauseDevSession", user: user, org: org, dev: dev}, &sandrunv1.PauseDevSessionRequest{OrganizationId: org, DevSessionId: dev}, c.devs.PauseDevSession)
	return present(res.GetDevSession(), err)
}
func (c *Client) ResumeDevSession(ctx context.Context, user, org, dev string) (*sandrunv1.DevSession, error) {
	res, err := unary(ctx, c, call{name: "ResumeDevSession", user: user, org: org, dev: dev}, &sandrunv1.ResumeDevSessionRequest{OrganizationId: org, DevSessionId: dev}, c.devs.ResumeDevSession)
	return present(res.GetDevSession(), err)
}
func (c *Client) WriteDevSessionFile(ctx context.Context, user string, req *sandrunv1.WriteDevSessionFileRequest) (*sandrunv1.WriteDevSessionFileResponse, error) {
	return unary(ctx, c, call{name: "WriteDevSessionFile", user: user, org: req.OrganizationId, dev: req.DevSessionId}, req, c.devs.WriteDevSessionFile)
}

// stream wraps a server stream with the silence watchdog and one log record
// at its end.
type stream[Res, Event any] struct {
	c      *Client
	ctx    context.Context
	call   call
	res    *connect.ServerStreamForClient[Res]
	event  func(*Res) *Event
	cancel context.CancelFunc
	silent *time.Timer
	ended  bool
}

func open[Req, Res, Event any](ctx context.Context, c *Client, k call, msg *Req, do func(context.Context, *connect.Request[Req]) (*connect.ServerStreamForClient[Res], error), event func(*Res) *Event) (*stream[Res, Event], error) {
	k.start = time.Now()
	live, cancel := context.WithCancel(ctx)
	// Opening the stream has the same silence limit as the open stream.
	silent := time.AfterFunc(streamSilence, cancel)
	req := connect.NewRequest(msg)
	err := c.authorize(live, req.Header(), k.user)
	var res *connect.ServerStreamForClient[Res]
	if err == nil {
		res, err = do(live, req)
	}
	if err != nil {
		silent.Stop()
		cancel()
		c.done(ctx, k, err)
		return nil, err
	}
	return &stream[Res, Event]{c: c, ctx: ctx, call: k, res: res, event: event, cancel: cancel, silent: silent}, nil
}
func (s *stream[Res, Event]) finish(err error) {
	if !s.ended {
		s.ended = true
		s.c.done(s.ctx, s.call, err)
	}
}
func (s *stream[Res, Event]) Next() (*Event, error) {
	if s.res.Receive() {
		s.silent.Reset(streamSilence)
		// An exec response wraps one event. Without it, the stream is broken.
		event, err := present(s.event(s.res.Msg()), nil)
		if err != nil {
			s.finish(err)
		}
		return event, err
	}
	err := s.res.Err()
	if err != nil && s.ctx.Err() == nil && Code(err) == connect.CodeCanceled {
		err = connect.NewError(connect.CodeUnavailable, errors.New("the SandRun stream was silent for too long"))
	}
	s.finish(err)
	if err == nil {
		err = io.EOF
	}
	return nil, err
}
func (s *stream[Res, Event]) Close() {
	s.silent.Stop()
	s.cancel()
	_ = s.res.Close()
	s.finish(context.Canceled)
}

func (c *Client) ExecDevSession(ctx context.Context, user string, req *sandrunv1.ExecDevSessionRequest) (ExecStream, error) {
	s, err := open(ctx, c, call{name: "ExecDevSession", user: user, org: req.OrganizationId, dev: req.DevSessionId, exec: req.ExecId}, req, c.devs.ExecDevSession, (*sandrunv1.ExecDevSessionResponse).GetEvent)
	if err != nil {
		return nil, err
	}
	return s, nil
}
func (c *Client) AttachDevSessionExec(ctx context.Context, user string, req *sandrunv1.AttachDevSessionExecRequest) (ExecStream, error) {
	s, err := open(ctx, c, call{name: "AttachDevSessionExec", user: user, org: req.OrganizationId, dev: req.DevSessionId, exec: req.ExecId}, req, c.devs.AttachDevSessionExec, (*sandrunv1.AttachDevSessionExecResponse).GetEvent)
	if err != nil {
		return nil, err
	}
	return s, nil
}
func (c *Client) ReadDevSessionFile(ctx context.Context, user string, req *sandrunv1.ReadDevSessionFileRequest) (FileStream, error) {
	same := func(r *sandrunv1.ReadDevSessionFileResponse) *sandrunv1.ReadDevSessionFileResponse { return r }
	s, err := open(ctx, c, call{name: "ReadDevSessionFile", user: user, org: req.OrganizationId, dev: req.DevSessionId}, req, c.devs.ReadDevSessionFile, same)
	if err != nil {
		return nil, err
	}
	return s, nil
}
