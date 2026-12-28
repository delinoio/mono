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

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
	"github.com/delinoio/mono/oss-servers/gateway/secrets"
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
		var in syncInput
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		if in.Provider == "" {
			return nil, invalid("/Provider", "Select the provider to sync.", "Call provider.list to see the configured providers.")
		}
		return g.syncModels(ctx, actor, ws, in.Provider, in.Key)
	case "playground":
		var in playgroundInput
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		if err := in.validate(); err != nil {
			return nil, err
		}
		infer := g.playgroundInfer
		if infer == nil {
			infer = g.infer
		}
		return g.playground(ctx, actor, ws, in, infer)
	default:
		return nil, errInvalid
	}
}

type syncInput struct{ Provider, Key string }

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
		if !ok || p.Mock {
			return invalid("/Provider", "This real provider does not exist in the workspace.", "Call provider.list to see the configured providers.")
		}
		if p.RequiresKey && key == "" {
			return invalid("/Key", "This provider needs a credential.", "Call credential.list to see the registered credentials.")
		}
		epoch = sp.Epoch
		if key != "" {
			cred, ok = sp.Credentials[key]
			if !ok || !cred.serves(name) || cred.Users != nil && !slices.Contains(cred.Users, actor) || !s.canSync(ws, cred, actor) {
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
		token, refreshErr = secrets.Resolve(ctx, g.key, ws, key, p.BaseURL, cred.Value)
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
			if !ok || current.Revision != cred.Revision || !s.canSync(ws, current, actor) {
				return errDenied
			}
			current.Status.Record(refreshed, refreshErr)
			sp.Credentials[key] = current
		}
		if inv := s.Catalog.Workspaces[ws][name]; inv != nil && inv.Status.LastAttempt.After(refreshed) {
			return catalog.ErrUnavailable
		}
		g.attachCatalog(s)
		syncErr = s.Catalog.Sync(ws, name, updates, time.Now())
		if syncErr == nil {
			s.recordModelList(ws, key, time.Now())
		}
		if inv := s.Catalog.Workspaces[ws][name]; inv != nil {
			status = inv.Status
		}
		g.adoptModels(s, ws)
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

func (in playgroundInput) validate() error {
	switch {
	case !in.Confirm:
		return invalid("/Confirm", "Set Confirm to true.", "The call sends the text to each model and can cost money.")
	case strings.TrimSpace(in.Text) == "":
		return invalid("/Text", "The text must not be blank.", "")
	case in.Token == "":
		return invalid("/Token", "Send the token of a virtual key.", "")
	case len(in.Models) == 0 || len(in.Models) > 16:
		return invalid("/Models", "Select from 1 to 16 model aliases.", "")
	}
	for i, m := range in.Models {
		if strings.TrimSpace(m) == "" || slices.Contains(in.Models[:i], m) {
			return invalid(schema.Path("Models", i), "Each alias must be different and must not be blank.", "")
		}
	}
	return nil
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
