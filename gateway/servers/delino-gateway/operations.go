// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/delino-gateway/servers/delino-gateway/catalog"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/identity"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/secrets"
)

type operationPeer struct{}

func withOperationPeer(ctx context.Context, addr string) context.Context {
	return context.WithValue(ctx, operationPeer{}, addr)
}

// Execute authorizes and audits these operations. Run external I/O between
// transactions and verify current access again before applying the results.
func (g *gateway) operation(ctx context.Context, actor, ws, action string, raw json.RawMessage) (any, error) {
	switch action {
	case "model.sync":
		var in struct{ Provider, Key string }
		if decode(raw, &in) != nil || in.Provider == "" {
			return nil, errInvalid
		}
		return g.syncModels(ctx, actor, ws, in.Provider, in.Key)
	case "playground":
		var in playgroundInput
		if decode(raw, &in) != nil || !in.valid() {
			return nil, errInvalid
		}
		return g.playground(ctx, actor, ws, in, g.infer)
	default:
		return nil, errInvalid
	}
}

func (g *gateway) syncModels(ctx context.Context, actor, ws, name, key string) (any, error) {
	var p provider
	var cred credential
	var epoch uint64
	if err := g.db.View(ctx, func(s *state) error {
		if !s.Identity.Authorize(actor, ws, identity.ManageKeys) {
			return errDenied
		}
		sp := s.space(ws)
		var ok bool
		p, ok = sp.Config.Providers[name]
		if !ok || p.Mock || p.RequiresKey && key == "" {
			return errInvalid
		}
		epoch = sp.Epoch
		if key != "" {
			cred, ok = sp.Credentials[key]
			if !ok || cred.Provider != name || cred.Users != nil && !slices.Contains(cred.Users, actor) {
				return errDenied
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	var token string
	var refreshErr error
	if key != "" {
		token, refreshErr = secrets.Resolve(ctx, g.key, ws, key, cred.Value)
	}
	refreshed := time.Now()
	var updates []catalog.Update
	if refreshErr == nil {
		// A nil snapshot marks the model inventory stale. Do not return upstream
		// diagnostics or send an unauthenticated request on a failed secret read.
		updates, _ = catalog.Fetch(ctx, nil, p.BaseURL, token)
	}
	var syncErr error
	var status any
	err := g.db.Update(ctx, func(s *state) error {
		if !s.Identity.Authorize(actor, ws, identity.ManageKeys) {
			return errDenied
		}
		sp := s.space(ws)
		if sp.Epoch != epoch || sp.Config.Providers[name].BaseURL != p.BaseURL {
			return errDenied
		}
		if key != "" {
			current, ok := sp.Credentials[key]
			if !ok || current.Revision != cred.Revision {
				return errDenied
			}
			current.Status.Record(refreshed, refreshErr)
			sp.Credentials[key] = current
		}
		if inv := s.Catalog.Workspaces[ws][name]; inv != nil && inv.Status.LastAttempt.After(refreshed) {
			return catalog.ErrUnavailable
		}
		syncErr = s.Catalog.Sync(ws, name, updates, time.Now())
		if inv := s.Catalog.Workspaces[ws][name]; inv != nil {
			status = inv.Status
		}
		s.Privacy.Invalidate(ws)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return status, syncErr
}

type playgroundInput struct {
	Token, Text string
	Models      []string
	Confirm     bool
}

func (in playgroundInput) valid() bool {
	if !in.Confirm || strings.TrimSpace(in.Text) == "" || in.Token == "" || len(in.Models) == 0 || len(in.Models) > 16 {
		return false
	}
	for i, m := range in.Models {
		if strings.TrimSpace(m) == "" || slices.Contains(in.Models[:i], m) {
			return false
		}
	}
	return true
}

type playgroundResult struct {
	RequestID, Alias, Model, Provider, Code, Text string
	Status                                        int
	FirstMS, DurationMS, Tokens, MicroUSD         int64
	Mock, Unsettled                               bool
}

const chatEndpoint = "/v1/chat/completions"

func (g *gateway) playground(ctx context.Context, actor, ws string, in playgroundInput, infer http.HandlerFunc) ([]playgroundResult, error) {
	peer, _ := ctx.Value(operationPeer{}).(string)
	if peer == "" {
		return nil, errDenied
	}
	results := make([]playgroundResult, 0, len(in.Models))
	for _, alias := range in.Models {
		if err := g.db.View(ctx, func(s *state) error {
			a, err := s.Keys.Authenticate(in.Token, "", time.Now())
			if err != nil || a.Workspace != ws || !s.Identity.Authorize(actor, ws, identity.Use) {
				return errDenied
			}
			return nil
		}); err != nil {
			return nil, err
		}
		body, _ := json.Marshal(map[string]any{"model": alias, "messages": []map[string]string{{"role": "user", "content": in.Text}}})
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, chatEndpoint, bytes.NewReader(body))
		req.RemoteAddr = peer
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+in.Token)
		rec := httptest.NewRecorder()
		infer(rec, req)
		result := playgroundResult{RequestID: rec.Header().Get("X-Request-ID"), Alias: alias, Status: rec.Code, Code: rec.Header().Get("X-Delino-Gateway-Code")}
		if rec.Code == http.StatusOK {
			var out struct {
				Choices []struct{ Message struct{ Content string } }
			}
			if json.Unmarshal(rec.Body.Bytes(), &out) == nil && len(out.Choices) > 0 {
				result.Text = out.Choices[0].Message.Content
			}
		}
		if err := g.db.View(ctx, func(s *state) error {
			if !s.Identity.Authorize(actor, ws, identity.Use) {
				return errDenied
			}
			if tr := s.Requests[result.RequestID]; tr != nil && tr.Workspace == ws {
				result.Model, result.Provider = tr.Model, tr.Provider
				result.FirstMS, result.DurationMS = tr.FirstMS, tr.DurationMS
				result.Tokens, result.MicroUSD = tr.Tokens, tr.MicroUSD
				result.Mock, result.Unsettled = tr.Mock, tr.Unsettled
			}
			return nil
		}); err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	return results, nil
}
