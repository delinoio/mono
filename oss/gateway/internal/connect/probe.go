// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

const chatOperation = "/v1/chat/completions"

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
	if err := k.probe(ctx, r, model); err != nil {
		r.step(StepVerify, "The test request did not succeed: "+err.Error(), "")
		return
	}
	r.Status, r.CheckedBy = Connected, ByTestRequest
	r.NextSteps = slices.DeleteFunc(r.NextSteps, func(s Step) bool { return s.Code == StepVerify || s.Code == StepReconnect })
}

// TestAccount sends a test request with an account that exists.
func (k *Connector) TestAccount(ctx context.Context, name, model string) (Result, error) {
	target, err := k.Find(ctx, name)
	if err != nil {
		return Result{}, err
	}
	results := []Result{{Name: name, Service: target.Service.ID, Pool: strings.Join(target.Pools, ", "), Status: Unverified, CheckedBy: Unchecked, Providers: target.Providers, NextSteps: []Step{}}}
	k.Check(ctx, results, false)
	k.Test(ctx, &results[0], model)
	return results[0], nil
}

func (k *Connector) probe(ctx context.Context, r *Result, model string) error {
	var providers []struct {
		Name       string
		Operations []string
	}
	if err := k.Caller.Call(ctx, "provider.list", struct{}{}, &providers); err != nil {
		return err
	}
	provider := ""
	for _, p := range providers {
		if provider == "" && slices.Contains(r.Providers, p.Name) && (len(p.Operations) == 0 || slices.Contains(p.Operations, chatOperation)) {
			provider = p.Name
		}
	}
	if provider == "" {
		return errors.New("the test supports only a service with " + chatOperation)
	}
	if model == "" {
		var err error
		if model, err = k.cheapest(ctx, provider); err != nil {
			return err
		}
	}
	name := "connect-test-" + strings.ToLower(strings.Map(func(c rune) rune {
		if c == '-' || c == '_' {
			return -1
		}
		return c
	}, randomText(9)))
	// Undo also what a failed call left, because its outcome can be unknown.
	defer func() {
		undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeTimeout)
		defer cancel()
		var refused *Problem
		if err := k.Caller.Call(undo, "alias.delete", map[string]string{"Name": name}, nil); err != nil && !(errors.As(err, &refused) && refused.Code != "permission_denied") {
			r.step(StepCleanUp, "The temporary alias "+name+" can still exist. Delete it.", k.Commands.rpc("alias.delete", map[string]string{"Name": name}))
		}
	}()
	if err := k.Caller.Call(ctx, "alias.set", map[string]any{"Name": name, "Routes": []map[string]string{{"Provider": provider, "Key": r.Name, "Model": model}}}, nil); err != nil {
		return err
	}
	var key struct{ KeyID, Token string }
	if err := k.Caller.Call(ctx, "key.issue", map[string]any{"Name": name, "Requests": 1, "ExpiresAt": time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339)}, &key); err != nil {
		return err
	}
	defer func() {
		undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeTimeout)
		defer cancel()
		if k.Caller.Call(undo, "key.revoke", map[string]string{"KeyID": key.KeyID}, nil) != nil {
			r.step(StepCleanUp, "The temporary virtual key "+name+" is valid for ten minutes. Revoke it if you do not want to wait.", k.Commands.rpc("key.revoke", map[string]string{"KeyID": key.KeyID}))
		}
	}()
	var answers []struct {
		Status int
		Code   string
	}
	if err := k.Caller.Call(ctx, "playground", map[string]any{"Token": key.Token, "Text": "Reply with OK.", "Models": []string{name}, "Confirm": true}, &answers); err != nil {
		return err
	}
	if len(answers) == 1 && answers[0].Status == 200 {
		return nil
	}
	if rows, err := k.usage(ctx); err == nil && slices.ContainsFunc(rows, func(row usageRow) bool { return row.Key == r.Name && row.Status == "reconnect_needed" }) {
		r.Status, r.CheckedBy = Rejected, ByTestRequest
		return errors.New("the provider refused the key")
	}
	if len(answers) == 1 {
		return errors.New("the gateway answered HTTP " + strconv.Itoa(answers[0].Status) + " (" + cmp.Or(clean(answers[0].Code), "no code") + ") for the model " + clean(model) + ". Select another model with --test-model")
	}
	return errors.New("the gateway returned no answer")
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
		Stale                   bool
	}
	if err := k.Caller.Call(ctx, "model.list", map[string]string{"Provider": provider}, &models); err != nil {
		return "", err
	}
	best, lowest := "", 0.0
	for _, m := range models {
		in, err := strconv.ParseFloat(m.InputUSD, 64)
		out, err2 := strconv.ParseFloat(m.OutputUSD, 64)
		// A model without an output price does not generate text.
		if m.Stale || err != nil || err2 != nil || out == 0 {
			continue
		}
		if best == "" || in+out < lowest {
			best, lowest = m.ID, in+out
		}
	}
	if best == "" {
		return "", errors.New("no model of this service has a price. Select a model with --test-model")
	}
	return best, nil
}
