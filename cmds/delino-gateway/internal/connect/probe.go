// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	chatOperation   = "/v1/chat/completions"
	modelsOperation = "/v1/models"
)

type providerRow struct {
	Name, BaseURL string
	Operations    []string
}

// probeTimeout bounds the test and its clean-up when the caller goes away.
const probeTimeout = 30 * time.Second

// Test sends one short request with exactly this account. It can cost money, so
// call it only when the person asked for it. A temporary alias and a temporary
// virtual key keep the test away from the routes of the workspace. Both are
// removed in any case. An empty model selects a cheap one.
func (k *Connector) Test(ctx context.Context, r *Result, model string) {
	if r.Status == Failed {
		return
	}
	sent, err := k.probe(ctx, r, model)
	refused := false
	if sent {
		// The request can change the status that the overview shows.
		if rows, failure := k.usage(ctx); failure == nil {
			if i := slices.IndexFunc(rows, func(row usageRow) bool { return row.Key == r.Name }); i >= 0 {
				refused = rows[i].Status == reconnectNeeded
				if r.Overview != nil {
					r.Overview.Status, r.Overview.Until, r.Overview.LastUsed, r.Overview.IdleDays = rows[i].Status, rows[i].Until, rows[i].LastUsed, rows[i].IdleDays
				}
			}
		}
	}
	switch {
	case err == nil:
		r.Status, r.CheckedBy = Connected, ByTestRequest
		r.drop(StepVerify, StepReconnect)
	case refused:
		r.Status, r.CheckedBy = Rejected, ByTestRequest
		r.drop(StepVerify, StepReconnect)
		r.NextSteps = slices.Insert(r.NextSteps, 0, k.reconnect(r.Name))
	default:
		r.step(StepVerify, "The test request did not succeed: "+err.Error(), "")
	}
}

func (r *Result) drop(codes ...StepCode) {
	r.NextSteps = slices.DeleteFunc(r.NextSteps, func(s Step) bool { return slices.Contains(codes, s.Code) })
}

// TestAccount sends a test request with an account that exists.
func (k *Connector) TestAccount(ctx context.Context, name, model string) (Result, error) {
	target, err := k.Find(ctx, name)
	if err != nil {
		return Result{}, err
	}
	results := []Result{{Name: name, Service: target.Service.ID, Pool: strings.Join(target.Pools, ", "), Status: Unverified, CheckedBy: Unchecked, Providers: target.Providers, NextSteps: []Step{}, service: target.Service}}
	k.Check(ctx, results, false)
	k.Test(ctx, &results[0], model)
	return results[0], nil
}

// probe reports whether the gateway answered the test request.
func (k *Connector) probe(ctx context.Context, r *Result, model string) (sent bool, err error) {
	var providers []providerRow
	if err := k.Caller.Call(ctx, "provider.list", struct{}{}, &providers); err != nil {
		return false, err
	}
	provider := ""
	for _, p := range providers {
		if provider == "" && slices.Contains(r.Providers, p.Name) && (len(p.Operations) == 0 || slices.Contains(p.Operations, chatOperation)) {
			provider = p.Name
		}
	}
	if provider == "" {
		return false, errors.New("the test supports only a service with " + chatOperation)
	}
	if model == "" {
		if model, err = k.cheapest(ctx, provider); err != nil {
			return false, err
		}
	}
	name := "connect-test-" + strings.ToLower(strings.Map(func(c rune) rune {
		if c == '-' || c == '_' {
			return -1
		}
		return c
	}, randomText(9)))
	err = k.Caller.Call(ctx, "alias.set", map[string]any{"Name": name, "Routes": []map[string]string{{"Provider": provider, "Key": r.Name, "Model": model}}}, nil)
	if err != nil && problem(err).Refused() {
		return false, err // The gateway created nothing.
	}
	// After any other failure the outcome is unknown, so delete the alias also
	// then.
	defer func() {
		undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeTimeout)
		defer cancel()
		if err := k.Caller.Call(undo, "alias.delete", map[string]string{"Name": name}, nil); err != nil && !missingName(err) {
			r.step(StepCleanUp, "The temporary alias "+name+" can still exist. Delete it.", k.Commands.rpc("alias.delete", map[string]string{"Name": name}))
		}
	}()
	if err != nil {
		return false, err
	}
	var key struct{ KeyID, Token string }
	err = k.Caller.Call(ctx, "key.issue", map[string]any{"Name": name, "Requests": 1, "ExpiresAt": time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339)}, &key)
	if err != nil && problem(err).Refused() {
		return false, err // The gateway issued nothing.
	}
	defer func() {
		undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeTimeout)
		defer cancel()
		k.dropKey(undo, r, name, key.KeyID)
	}()
	if err == nil && (key.KeyID == "" || key.Token == "") {
		err = errors.New("the gateway returned an unexpected result for key.issue")
	}
	if err != nil {
		return false, err
	}
	var answers []struct {
		Status int
		Code   string
	}
	if err := k.Caller.Call(ctx, "playground", map[string]any{"Token": key.Token, "Text": "Reply with OK.", "Models": []string{name}, "Confirm": true}, &answers); err != nil {
		return false, err
	}
	if len(answers) == 1 && answers[0].Status == 200 {
		return true, nil
	}
	if len(answers) == 1 {
		return true, errors.New("the gateway answered HTTP " + strconv.Itoa(answers[0].Status) + " (" + cmp.Or(clean(answers[0].Code), "no code") + ") for the model " + clean(model) + ". Select another model with --test-model")
	}
	return false, errors.New("the gateway returned no answer")
}

// dropKey revokes the temporary virtual key. Without an ID, the outcome of its
// issue is unknown, so the generated name shows whether it exists.
func (k *Connector) dropKey(ctx context.Context, r *Result, name, id string) {
	if id == "" {
		var keys []struct {
			ID, Name  string
			RevokedAt time.Time
		}
		if k.Caller.Call(ctx, "key.list", struct{}{}, &keys) != nil {
			r.step(StepCleanUp, "The temporary virtual key "+name+" may exist. If it does, it is valid for ten minutes. If you do not want to wait, find the ID of the key with this name in the result of key.list, and revoke it with key.revoke.", k.Commands.rpc("key.list", nil))
			return
		}
		for _, key := range keys {
			if key.Name == name && key.RevokedAt.IsZero() {
				id = key.ID
			}
		}
		if id == "" {
			return // The gateway issued nothing.
		}
	}
	if k.Caller.Call(ctx, "key.revoke", map[string]string{"KeyID": id}, nil) != nil {
		r.step(StepCleanUp, "The temporary virtual key "+name+" is valid for ten minutes. Revoke it if you do not want to wait.", k.Commands.rpc("key.revoke", map[string]string{"KeyID": id}))
	}
}

// missingName reports the one refusal of a delete action that proves that there
// is nothing to delete.
func missingName(err error) bool {
	var p *Problem
	return errors.As(err, &p) && p.Code == "invalid_argument" && p.Field == "/Name"
}

// clean limits text of a provider to one short printable line.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if len(s) > 200 {
		s = s[:200]
	}
	return strings.ToValidUTF8(s, "")
}

func (k *Connector) cheapest(ctx context.Context, provider string) (string, error) {
	var models []struct {
		ID, InputUSD, OutputUSD string
		Features                []string
		Stale, Deprecated       bool
		RetiresAt               *time.Time
	}
	if err := k.Caller.Call(ctx, "model.list", map[string]string{"Provider": provider}, &models); err != nil {
		return "", err
	}
	best, lowest := "", 0.0
	for _, m := range models {
		in, err := strconv.ParseFloat(m.InputUSD, 64)
		out, err2 := strconv.ParseFloat(m.OutputUSD, 64)
		if m.Stale || m.Deprecated || m.RetiresAt != nil && !time.Now().Before(*m.RetiresAt) || err != nil || err2 != nil {
			continue
		}
		// A model that generates text has an output price or, with the known zero
		// rates of a plan, the feature streaming. An embedding model has neither.
		if out == 0 && !slices.Contains(m.Features, "streaming") {
			continue
		}
		// A free model of a metered service often has a low limit, so use a model
		// with a price first.
		cost := in + out
		if cost == 0 {
			cost = math.MaxFloat64
		}
		if best == "" || cost < lowest {
			best, lowest = m.ID, cost
		}
	}
	if best == "" {
		return "", errors.New("no text model of this service has a known price. Select a model with --test-model")
	}
	return best, nil
}
