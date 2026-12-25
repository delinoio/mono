// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Fetch reads an OpenAI-compatible model index with optional OpenRouter
// metadata. Only call it with the registered provider origin and credential.
func Fetch(ctx context.Context, client *http.Client, baseURL, key string) ([]Update, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return nil, ErrInvalid
	}
	// Accept the same plain HTTP hosts as provider registration.
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())) {
		return nil, ErrInvalid
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(u.Path, "/v1") {
		u.Path += "/v1"
	}
	u.Path += "/models"
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, ErrInvalid
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if client == nil {
		client = http.DefaultClient
	}
	bounded := *client
	bounded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := bounded.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ErrUnavailable
	}
	const limit = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit {
		return nil, ErrUnavailable
	}
	return parseModels(raw)
}

func parseModels(raw []byte) ([]Update, error) {
	var page struct {
		HasMore bool `json:"has_more"`
		Data    []struct {
			ID           string
			Context      int64 `json:"context_length"`
			Pricing      struct{ Prompt, Completion string }
			Parameters   []string `json:"supported_parameters"`
			Architecture struct {
				Inputs []string `json:"input_modalities"`
			}
			Expires string `json:"expiration_date"`
		}
	}
	if json.Unmarshal(raw, &page) != nil || page.Data == nil || page.HasMore {
		return nil, ErrUnavailable
	}
	out := make([]Update, 0, len(page.Data))
	for _, row := range page.Data {
		u := Update{ID: row.ID, InputUSD: row.Pricing.Prompt, OutputUSD: row.Pricing.Completion, Context: row.Context}
		// Dynamic-price routers return -1 when there is no fixed token rate.
		if u.InputUSD == "-1" {
			u.InputUSD = ""
		}
		if u.OutputUSD == "-1" {
			u.OutputUSD = ""
		}
		if row.Parameters != nil {
			u.Features = []string{}
			for _, name := range []string{"tools", "structured_outputs", "reasoning"} {
				if slices.Contains(row.Parameters, name) {
					u.Features = append(u.Features, name)
				}
			}
		}
		if slices.Contains(row.Architecture.Inputs, "image") {
			u.Features = append(u.Features, "images")
		}
		if row.Expires != "" {
			expiry, err := time.Parse(time.DateOnly, row.Expires)
			if err != nil {
				return nil, ErrUnavailable
			}
			u.RetiresAt = &expiry
		}
		if u.validate() != nil {
			return nil, ErrUnavailable
		}
		out = append(out, u)
	}
	return out, nil
}
