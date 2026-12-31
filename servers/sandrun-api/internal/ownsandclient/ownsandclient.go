// SPDX-License-Identifier: FSL-1.1-ALv2

// Package ownsandclient is the sandrun-api side of the OwnSand API: a small
// Client interface over the OwnSand Go SDK (go/ownsand), so tests can use a
// fake (package ownsandfake), and an instrumented wrapper that counts every
// call in sandrun_ownsand_calls_total{rpc,code} and logs each logical operation result.
// SandRun uses OwnSand only through the public API with the OwnSand API key of
// each organization; it never imports code from servers/ownsand-api. The
// owning contract is docs/servers-sandrun-api-foundation.md (OwnSand link,
// Queue and dispatch, Logging).
package ownsandclient

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/connectcode"
	"github.com/delinoio/mono/servers/sandrun-api/internal/metrics"
)

// ErrTemplateNotFound is the cause of the not_found error that TemplateGuestOS
// returns after it scanned the complete template list without a match. Use
// TemplateConfirmedMissing to read it.
var ErrTemplateNotFound = errors.New("template not found")

// TemplateConfirmedMissing reports whether a TemplateGuestOS error proves that
// the template does not exist: OwnSand itself answered not_found, or the
// adapter found no match in the complete template list. A not_found code that
// the client made from the plain HTTP 404 of an intermediary (for example a
// proxy or a wrong base path) proves nothing about the template, so it is not
// a confirmed absence.
func TemplateConfirmedMissing(err error) bool {
	if err == nil || connect.CodeOf(err) != connect.CodeNotFound {
		return false
	}
	return errors.Is(err, ErrTemplateNotFound) || connect.IsWireError(err)
}

// Client is one OwnSand organization, authenticated with its API key.
// Errors are Connect errors of the OwnSand API (or of the SDK's data path)
// and never contain the key.
type Client interface {
	// ListDevices returns every device that is not removed.
	ListDevices(ctx context.Context) ([]*ownsandv1.Device, error)
	// TemplateGuestOS returns the guest OS of a template (the guest OS of
	// its snapshot). An unknown template fails with not_found that
	// TemplateConfirmedMissing recognizes. Any other error, including a
	// not_found without such proof, leaves the template state unknown.
	TemplateGuestOS(ctx context.Context, templateID string) (ownsandv1.GuestOs, error)
	// CreateSandbox sends the request as given, including the caller's
	// idempotency_key, without retries: the caller stores the key first and
	// retries with the same key.
	CreateSandbox(ctx context.Context, req *ownsandv1.CreateSandboxRequest) (*ownsandv1.Sandbox, error)
	// GetSandboxByCreateRequest reads the sandbox bound to the original create
	// request and its unexpired idempotency key.
	GetSandboxByCreateRequest(ctx context.Context, req *ownsandv1.CreateSandboxRequest) (*ownsandv1.Sandbox, error)
	// ListSandboxPage returns one page of sandboxes that have not ended.
	ListSandboxPage(ctx context.Context, pageToken string) (*ownsandv1.ListSandboxesResponse, error)
	GetSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error)
	DeleteSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error)
	// PauseSandbox and ResumeSandbox return when the device confirmed the new
	// state. When ctx ends first, the command can still take effect, and a
	// repeated call confirms it.
	PauseSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error)
	ResumeSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error)

	// Data path operations (OwnSand relay). They block until the operation
	// ends or ctx ends; the SDK continues an interrupted relay stream.
	Exec(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error)
	AttachExec(ctx context.Context, sandboxID, execID string, p ownsand.AttachParams) (*ownsand.ExecResult, error)
	ReadFile(ctx context.Context, sandboxID string, p ownsand.FileReadParams, w io.Writer) (int64, error)
	// OpenFileWrite returns a write that takes its chunks in separate calls.
	OpenFileWrite(sandboxID string, p ownsand.FileWriteParams) (FileWrite, error)
}

type capacityListDevicesKey struct{}

// ListDevicesForCapacity lists devices with explicit Connect code checking for
// HTTP 403. Capacity uses the wire flag to identify an OwnSand key rejection.
func ListDevicesForCapacity(ctx context.Context, client Client) ([]*ownsandv1.Device, error) {
	return client.ListDevices(context.WithValue(ctx, capacityListDevicesKey{}, true))
}

// FileWrite is one file write of ownsand.FileWrite. A call returns the
// validated acknowledgement with the caller context error when the guest
// acknowledged the chunk before the context ended.
type FileWrite interface {
	WriteChunk(ctx context.Context, offset int64, data []byte) (*ownsandv1.WriteFileResponse, error)
	Finish(ctx context.Context, offset int64, data []byte, sizeBytes int64, mode uint32) (*ownsandv1.WriteFileResponse, error)
}

// Factory returns a client for an OwnSand organization and its API key.
type Factory interface {
	New(ownsandOrganizationID, apiKey string) (Client, error)
}

// SDKFactory builds clients on the OwnSand Go SDK.
type SDKFactory struct {
	// TokenSource supplies the SandRun machine token for hosted links.
	TokenSource ownsand.TokenSource
	// BaseURL is the OwnSand API origin.
	BaseURL string
	// Logger receives the SDK's own debug records (no secrets).
	Logger *slog.Logger
}

// New returns an SDK client. The data path uses the OwnSand relay
// (recorded decision in the contract): sandrun-api is a server that relays one
// operation per RPC, so a peer-to-peer session per call would only add setup
// time.
func (f SDKFactory) New(ownsandOrganizationID, apiKey string) (Client, error) {
	client := newHTTPClient(f.BaseURL, ownsandOrganizationID, f.Logger)
	if f.TokenSource != nil {
		client.Transport = managedTransport{client.Transport, ownsandOrganizationID}
	}
	c, err := ownsand.New(ownsand.Options{
		TokenSource:    f.TokenSource,
		BaseURL:        f.BaseURL,
		APIKey:         apiKey,
		OrganizationID: ownsandOrganizationID,
		Logger:         f.Logger,
		Transport:      ownsand.TransportRelay,
		// The transport keeps an intermediary's JSON 401 from looking like
		// an answer of OwnSand.
		HTTPClient: client,
		// Never read OWNSAND_API_KEY or OWNSAND_ORG from the server
		// environment.
		LookupEnv: func(string) (string, bool) { return "", false },
	})
	if err != nil {
		return nil, err
	}
	return &sdkClient{c: c, org: ownsandOrganizationID}, nil
}

type sdkClient struct {
	c   *ownsand.Client
	org string
}

func (s *sdkClient) ListDevices(ctx context.Context) ([]*ownsandv1.Device, error) {
	return s.listDevices(ctx, nil)
}

func (s *sdkClient) listDevices(ctx context.Context, observe func(error)) ([]*ownsandv1.Device, error) {
	var out []*ownsandv1.Device
	seen := make(map[string]struct{})
	token := ""
	for {
		res, err := s.c.Devices().List(ctx, &ownsandv1.ListDevicesRequest{OrganizationId: s.org, PageSize: 200, PageToken: token})
		if observe != nil {
			observe(err)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, res.GetDevices()...)
		if token = res.GetNextPageToken(); token == "" {
			return out, nil
		}
		if _, repeated := seen[token]; repeated {
			return nil, connect.NewError(connect.CodeInternal, errors.New("OwnSand ListDevices returned a repeated page token"))
		}
		seen[token] = struct{}{}
	}
}

func (s *sdkClient) TemplateGuestOS(ctx context.Context, templateID string) (ownsandv1.GuestOs, error) {
	return s.templateGuestOS(ctx, templateID, nil)
}

func (s *sdkClient) templateGuestOS(ctx context.Context, templateID string, observe func(rpc string, err error)) (ownsandv1.GuestOs, error) {
	seen := make(map[string]struct{})
	token := ""
	for {
		res, err := s.c.Snapshots().ListTemplates(ctx, &ownsandv1.ListTemplatesRequest{OrganizationId: s.org, PageSize: 200, PageToken: token})
		if observe != nil {
			observe("ListTemplates", err)
		}
		if err != nil {
			return 0, err
		}
		for _, t := range res.GetTemplates() {
			if t.GetTemplateId() == templateID {
				snap, err := s.c.Snapshots().Get(ctx, &ownsandv1.GetSnapshotRequest{OrganizationId: s.org, SnapshotId: t.GetSnapshotId()})
				if observe != nil {
					observe("GetSnapshot", err)
				}
				if err != nil {
					return 0, err
				}
				return snap.GetSnapshot().GetGuestOs(), nil
			}
		}
		if token = res.GetNextPageToken(); token == "" {
			return 0, connect.NewError(connect.CodeNotFound, ErrTemplateNotFound)
		}
		if _, repeated := seen[token]; repeated {
			return 0, connect.NewError(connect.CodeInternal, errors.New("OwnSand ListTemplates returned a repeated page token"))
		}
		seen[token] = struct{}{}
	}
}

func (s *sdkClient) CreateSandbox(ctx context.Context, req *ownsandv1.CreateSandboxRequest) (*ownsandv1.Sandbox, error) {
	res, err := s.c.Sandboxes().Create(ctx, req)
	if err != nil {
		return nil, err
	}
	return res.GetSandbox(), nil
}

func (s *sdkClient) GetSandboxByCreateRequest(ctx context.Context, req *ownsandv1.CreateSandboxRequest) (*ownsandv1.Sandbox, error) {
	res, err := s.c.Sandboxes().GetByCreateRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	return res.GetSandbox(), nil
}

func (s *sdkClient) ListSandboxPage(ctx context.Context, pageToken string) (*ownsandv1.ListSandboxesResponse, error) {
	return s.c.Sandboxes().List(ctx, &ownsandv1.ListSandboxesRequest{OrganizationId: s.org, PageSize: 200, PageToken: pageToken})
}

func (s *sdkClient) GetSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error) {
	res, err := s.c.Sandboxes().Get(ctx, &ownsandv1.GetSandboxRequest{OrganizationId: s.org, SandboxId: sandboxID})
	if err != nil {
		return nil, err
	}
	return res.GetSandbox(), nil
}

func (s *sdkClient) DeleteSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error) {
	res, err := s.c.Sandboxes().Delete(ctx, &ownsandv1.DeleteSandboxRequest{OrganizationId: s.org, SandboxId: sandboxID})
	if err != nil {
		return nil, err
	}
	return res.GetSandbox(), nil
}

func (s *sdkClient) PauseSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error) {
	res, err := s.c.Sandboxes().Pause(ctx, &ownsandv1.PauseSandboxRequest{OrganizationId: s.org, SandboxId: sandboxID})
	if err != nil {
		return nil, err
	}
	return res.GetSandbox(), nil
}

func (s *sdkClient) ResumeSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error) {
	res, err := s.c.Sandboxes().Resume(ctx, &ownsandv1.ResumeSandboxRequest{OrganizationId: s.org, SandboxId: sandboxID})
	if err != nil {
		return nil, err
	}
	return res.GetSandbox(), nil
}

func (s *sdkClient) sandbox(id string) (*ownsand.Sandbox, error) { return s.c.Sandbox(s.org, id) }

func (s *sdkClient) Exec(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
	sb, err := s.sandbox(sandboxID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sb.Close() }()
	return sb.Exec(ctx, p)
}

func (s *sdkClient) AttachExec(ctx context.Context, sandboxID, execID string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
	sb, err := s.sandbox(sandboxID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sb.Close() }()
	return sb.AttachExec(ctx, execID, p)
}

func (s *sdkClient) ReadFile(ctx context.Context, sandboxID string, p ownsand.FileReadParams, w io.Writer) (int64, error) {
	sb, err := s.sandbox(sandboxID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = sb.Close() }()
	return sb.ReadFileFrom(ctx, p, w)
}

func (s *sdkClient) OpenFileWrite(sandboxID string, p ownsand.FileWriteParams) (FileWrite, error) {
	sb, err := s.sandbox(sandboxID)
	if err != nil {
		return nil, err
	}
	// The relay transport keeps no session, so the handle needs no Close.
	return sb.OpenFileWrite(p)
}

const (
	rpcReadFile  = "ReadFile"
	rpcWriteFile = "WriteFile"
)

// Instrumented records OwnSand metrics and logs. It calls OnUnauthenticated
// when an OwnSand wire error indicates that OwnSand rejected the stored key.
type Instrumented struct {
	Inner   Client
	Metrics *metrics.Metrics
	Logger  *slog.Logger
	// OrganizationID is the SandRun organization, for the log records.
	OrganizationID    string
	OnUnauthenticated func()
}

// Observe records one call; the data path operations of later layers use it
// too.
func (c *Instrumented) Observe(ctx context.Context, rpc string, start time.Time, err error, attrs ...slog.Attr) {
	code := connectcode.Name(err)
	c.Metrics.OwnSandCall(rpc, code)
	c.logAndInvalidate(ctx, rpc, start, err, code, attrs...)
}

func (c *Instrumented) logAndInvalidate(ctx context.Context, rpc string, start time.Time, err error, code string, attrs ...slog.Attr) {
	all := append([]slog.Attr{
		slog.String("rpc", rpc), slog.String("code", code), slog.String("organization_id", c.OrganizationID),
		slog.Int64("duration_ms", time.Since(start).Milliseconds()),
	}, attrs...)
	level := slog.LevelInfo
	if err != nil && code != connect.CodeCanceled.String() {
		level = slog.LevelWarn
	}
	c.Logger.LogAttrs(ctx, level, "ownsand_call", all...)
	// Guest file operations can return their own status codes over the wire.
	// Their errors cannot establish that OwnSand rejected the stored key.
	if rpc == rpcReadFile || rpc == rpcWriteFile {
		return
	}
	// Only a wire error proves that OwnSand rejected the key. The Connect
	// client also reports an intermediary's HTTP 401 without a Connect code
	// as unauthenticated (see authErrorTransport for a JSON body); that
	// response must not mark a valid link INVALID.
	if connect.CodeOf(err) == connect.CodeUnauthenticated && connect.IsWireError(err) && c.OnUnauthenticated != nil {
		c.OnUnauthenticated()
	}
}

func (c *Instrumented) ListDevices(ctx context.Context) ([]*ownsandv1.Device, error) {
	const rpc = "ListDevices"
	start := time.Now()
	if sdk, ok := c.Inner.(*sdkClient); ok {
		devices, err := sdk.listDevices(ctx, func(err error) {
			c.Metrics.OwnSandCall(rpc, connectcode.Name(err))
		})
		c.logAndInvalidate(ctx, rpc, start, err, connectcode.Name(err))
		return devices, err
	}
	devices, err := c.Inner.ListDevices(ctx)
	c.Observe(ctx, rpc, start, err)
	return devices, err
}

func (c *Instrumented) TemplateGuestOS(ctx context.Context, templateID string) (ownsandv1.GuestOs, error) {
	start := time.Now()
	var g ownsandv1.GuestOs
	var err error
	// The log names the RPC that failed. It stays ListTemplates for a success
	// and for an error that SandRun derives from the list itself.
	loggedRPC := "ListTemplates"
	if sdk, ok := c.Inner.(*sdkClient); ok {
		g, err = sdk.templateGuestOS(ctx, templateID, func(rpc string, err error) {
			c.Metrics.OwnSandCall(rpc, connectcode.Name(err))
			if err != nil {
				loggedRPC = rpc
			}
		})
	} else {
		g, err = c.Inner.TemplateGuestOS(ctx, templateID)
		// An alternate client reports no per-RPC callback, so count the whole
		// lookup once as ListTemplates. logAndInvalidate below does not count.
		c.Metrics.OwnSandCall("ListTemplates", connectcode.Name(err))
	}
	// Keep one log and at most one key invalidation for the complete lookup.
	c.logAndInvalidate(ctx, loggedRPC, start, err, connectcode.Name(err), slog.String("ownsand_template_id", templateID))
	return g, err
}

func (c *Instrumented) CreateSandbox(ctx context.Context, req *ownsandv1.CreateSandboxRequest) (*ownsandv1.Sandbox, error) {
	start := time.Now()
	sb, err := c.Inner.CreateSandbox(ctx, req)
	c.Observe(ctx, "CreateSandbox", start, err, slog.String("sandbox_id", sb.GetSandboxId()), slog.String("runner_id", req.GetLabels()[LabelRunnerID]))
	return sb, err
}

func (c *Instrumented) GetSandboxByCreateRequest(ctx context.Context, req *ownsandv1.CreateSandboxRequest) (*ownsandv1.Sandbox, error) {
	start := time.Now()
	sb, err := c.Inner.GetSandboxByCreateRequest(ctx, req)
	c.Observe(ctx, "GetSandboxByCreateRequest", start, err, slog.String("sandbox_id", sb.GetSandboxId()), slog.String("runner_id", req.GetLabels()[LabelRunnerID]))
	return sb, err
}

func (c *Instrumented) ListSandboxPage(ctx context.Context, pageToken string) (*ownsandv1.ListSandboxesResponse, error) {
	start := time.Now()
	page, err := c.Inner.ListSandboxPage(ctx, pageToken)
	c.Observe(ctx, "ListSandboxes", start, err)
	return page, err
}

func (c *Instrumented) GetSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error) {
	start := time.Now()
	sb, err := c.Inner.GetSandbox(ctx, sandboxID)
	c.Observe(ctx, "GetSandbox", start, err, slog.String("sandbox_id", sandboxID))
	return sb, err
}

func (c *Instrumented) DeleteSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error) {
	start := time.Now()
	sb, err := c.Inner.DeleteSandbox(ctx, sandboxID)
	c.Observe(ctx, "DeleteSandbox", start, err, slog.String("sandbox_id", sandboxID))
	return sb, err
}

func (c *Instrumented) PauseSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error) {
	start := time.Now()
	sb, err := c.Inner.PauseSandbox(ctx, sandboxID)
	c.Observe(ctx, "PauseSandbox", start, err, slog.String("sandbox_id", sandboxID))
	return sb, err
}

func (c *Instrumented) ResumeSandbox(ctx context.Context, sandboxID string) (*ownsandv1.Sandbox, error) {
	start := time.Now()
	sb, err := c.Inner.ResumeSandbox(ctx, sandboxID)
	c.Observe(ctx, "ResumeSandbox", start, err, slog.String("sandbox_id", sandboxID))
	return sb, err
}

func (c *Instrumented) Exec(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
	start := time.Now()
	res, err := c.Inner.Exec(ctx, sandboxID, p)
	c.Observe(ctx, "Exec", start, err, slog.String("sandbox_id", sandboxID), slog.String("exec_id", p.ExecID))
	return res, err
}

func (c *Instrumented) AttachExec(ctx context.Context, sandboxID, execID string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
	start := time.Now()
	res, err := c.Inner.AttachExec(ctx, sandboxID, execID, p)
	c.Observe(ctx, "AttachExec", start, err, slog.String("sandbox_id", sandboxID), slog.String("exec_id", execID))
	return res, err
}

func (c *Instrumented) ReadFile(ctx context.Context, sandboxID string, p ownsand.FileReadParams, w io.Writer) (int64, error) {
	start := time.Now()
	n, err := c.Inner.ReadFile(ctx, sandboxID, p, w)
	c.Observe(ctx, rpcReadFile, start, err, slog.String("sandbox_id", sandboxID), slog.String("read_id", p.ReadID))
	return n, err
}

func (c *Instrumented) OpenFileWrite(sandboxID string, p ownsand.FileWriteParams) (FileWrite, error) {
	inner, err := c.Inner.OpenFileWrite(sandboxID, p)
	if err != nil {
		return nil, err
	}
	return &instrumentedWrite{c: c, inner: inner, sandboxID: sandboxID, writeID: p.WriteID}, nil
}

type instrumentedWrite struct {
	c                  *Instrumented
	inner              FileWrite
	sandboxID, writeID string
}

func (w *instrumentedWrite) WriteChunk(ctx context.Context, offset int64, data []byte) (*ownsandv1.WriteFileResponse, error) {
	start := time.Now()
	res, err := w.inner.WriteChunk(ctx, offset, data)
	w.c.Observe(ctx, rpcWriteFile, start, err, slog.String("sandbox_id", w.sandboxID), slog.String("write_id", w.writeID), slog.Int("size", len(data)))
	return res, err
}

func (w *instrumentedWrite) Finish(ctx context.Context, offset int64, data []byte, sizeBytes int64, mode uint32) (*ownsandv1.WriteFileResponse, error) {
	start := time.Now()
	res, err := w.inner.Finish(ctx, offset, data, sizeBytes, mode)
	w.c.Observe(ctx, rpcWriteFile, start, err, slog.String("sandbox_id", w.sandboxID), slog.String("write_id", w.writeID), slog.Int("size", len(data)), slog.Bool("finish", true))
	return res, err
}

// OwnSand labels of SandRun sandboxes. Labels hold no secrets.
const (
	LabelOrganizationID  = "sandrun.organization-id"
	LabelRunnerID        = "sandrun.runner-id"
	LabelRunnerProfileID = "sandrun.runner-profile-id"
)
