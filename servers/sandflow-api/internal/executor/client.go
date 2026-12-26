// SPDX-License-Identifier: FSL-1.1-ALv2

// Package executor delegates SandFlow attempts to the public services.
// Nothing in a workflow payload selects the credentials or the service URLs.
package executor

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/uuidv7"
	crew "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
	"github.com/delinoio/mono/servers/internal/logtomachine"
	"github.com/delinoio/mono/servers/sandflow-api/internal/engine"
)

const crewResource = "https://sandcrew.api.delino.io"

type Config struct {
	SandRunURL, SandCrewURL               string
	TokenEndpoint, ClientID, ClientSecret string
}

// Actor comes only from the authorized workflow and its saved execution settings.
type Actor struct {
	OwnerUserID, OrganizationID, RunnerProfileID string
	Vendor                                       crew.AgentVendor
}

type Client struct {
	runOrigin, crewOrigin string
	runTokens, crewTokens *logtomachine.Client
}

func New(cfg Config) (*Client, error) {
	if !validEndpoint(cfg.TokenEndpoint, true) || !validEndpoint(cfg.SandRunURL, false) ||
		!validEndpoint(cfg.SandCrewURL, false) || cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, errors.New("invalid SandFlow execution service configuration")
	}
	return &Client{
		runOrigin: cfg.SandRunURL, crewOrigin: cfg.SandCrewURL,
		runTokens:  logtomachine.New(cfg.TokenEndpoint, cfg.ClientID, cfg.ClientSecret, sandrun.DefaultBaseURL, "sandrun:act-for-user"),
		crewTokens: logtomachine.New(cfg.TokenEndpoint, cfg.ClientID, cfg.ClientSecret, crewResource, "sandcrew:act-for-user"),
	}, nil
}

func validEndpoint(raw string, allowPath bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "?#") ||
		(!allowPath && u.Path != "" && u.Path != "/") {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}

// delegatedTransport adds the acting user to every call, including the
// SandRun SDK's internal exec continuations. The SDK adds its own bearer.
type delegatedTransport struct {
	user   string
	tokens *logtomachine.Client
}

func (t delegatedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	req := r.Clone(r.Context())
	req.Header.Set("Delino-Acting-User", t.user)
	if t.tokens != nil {
		token, err := t.tokens.Token(r.Context())
		if err != nil {
			if r.Body != nil {
				_ = r.Body.Close()
			}
			return nil, errors.New("SandCrew authorization failed")
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return http.DefaultTransport.RoundTrip(req)
}

type bound struct {
	actor Actor
	run   *sandrun.Client
	crew  sandcrewv1connect.SessionServiceClient
}

func (c *Client) For(actor Actor) engine.Executor {
	actor.OrganizationID = strings.ToLower(actor.OrganizationID)
	actor.RunnerProfileID = strings.ToLower(actor.RunnerProfileID)
	b := &bound{actor: actor}
	if actor.OwnerUserID == "" || strings.TrimSpace(actor.OwnerUserID) != actor.OwnerUserID ||
		strings.ContainsAny(actor.OwnerUserID, "\r\n,") ||
		!uuidv7.Valid(actor.OrganizationID) || !uuidv7.Valid(actor.RunnerProfileID) {
		return b
	}
	run, err := sandrun.New(sandrun.Options{
		BaseURL: c.runOrigin, TokenSource: c.runTokens.Token,
		HTTPClient: &http.Client{Transport: delegatedTransport{user: actor.OwnerUserID}},
	})
	if err != nil {
		return b
	}
	b.run = run
	b.crew = sandcrewv1connect.NewSessionServiceClient(&http.Client{
		Transport:     delegatedTransport{user: actor.OwnerUserID, tokens: c.crewTokens},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, c.crewOrigin, connect.WithReadMaxBytes(8<<20))
	return b
}

func (b *bound) Execute(ctx context.Context, req engine.Request) (engine.Response, error) {
	var res engine.Response
	switch {
	case b.run == nil || !uuidv7.Valid(req.AttemptID):
		res.Error = "Invalid workflow identity or runner profile."
	case req.Kind == engine.KindManager || req.Kind == engine.KindAgent:
		res = b.agent(ctx, req)
	case req.Kind == engine.KindCommand || req.Kind == engine.KindScript:
		res = b.sandbox(ctx, req)
	default:
		res.Error = "Unknown operation."
	}
	if res.Error != "" {
		slog.WarnContext(ctx, "sandflow_execution_failed", "attempt_id", req.AttemptID, "kind", req.Kind)
	}
	return res, nil
}

// No RPC message or transport error can become part of a run or its logs.
func failed(res engine.Response, service string, err error) engine.Response {
	res.Pending = false
	res.Error = service + " request failed (" + connect.CodeOf(err).String() + ")."
	return res
}
