// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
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
	// Some providers reject the default name of an HTTP library.
	req.Header.Set("User-Agent", "delino-gateway")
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

// OpenRouter prices are decimal USD per token.
type rates struct {
	Prompt, Completion string
	Read               json.RawMessage `json:"input_cache_read"`
	Write              json.RawMessage `json:"input_cache_write"`
}

type pricing struct {
	rates
	Overrides json.RawMessage
}

// Dynamic-price routers return -1 when there is no fixed token rate.
func fixedRate(s string) string {
	if s == "-1" {
		return ""
	}
	return s
}

// An unfamiliar cache rate leaves the rate unknown. It must not reject the
// complete index of another OpenAI-compatible provider.
func cacheRate(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil || !decimal.MatchString(s) {
		return ""
	}
	return s
}

func (p pricing) apply(u *Update) {
	u.InputUSD, u.OutputUSD = fixedRate(p.Prompt), fixedRate(p.Completion)
	u.CachedUSD, u.CacheWriteUSD = cacheRate(p.Read), cacheRate(p.Write)
	var overrides []json.RawMessage
	_ = json.Unmarshal(p.Overrides, &overrides)
	for _, raw := range overrides {
		// An override can depend on the time of day or on other conditions that
		// a price tier cannot express. OpenRouter reports the charge of each
		// request, so read only the overrides that depend on the input alone.
		var conditions map[string]json.RawMessage
		var o struct {
			rates
			Above int64 `json:"min_prompt_tokens"`
		}
		if json.Unmarshal(raw, &conditions) != nil || json.Unmarshal(raw, &o) != nil || o.Above <= 0 {
			continue
		}
		if slices.ContainsFunc([]string{"min_unit_index", "utc_start", "utc_end", "utc_days"}, func(name string) bool { return conditions[name] != nil }) {
			continue
		}
		// A rate that the override omits keeps its ordinary value.
		u.Tiers = append(u.Tiers, metering.PriceTier{
			AboveInput: o.Above, InputUSD: cmp.Or(fixedRate(o.Prompt), u.InputUSD), OutputUSD: cmp.Or(fixedRate(o.Completion), u.OutputUSD),
			CachedUSD: cmp.Or(cacheRate(o.Read), u.CachedUSD), CacheWriteUSD: cmp.Or(cacheRate(o.Write), u.CacheWriteUSD),
		})
	}
	slices.SortFunc(u.Tiers, func(a, b metering.PriceTier) int { return cmp.Compare(a.AboveInput, b.AboveInput) })
	if metering.CheckTiers(ErrInvalid, u.Tiers, validRate) != nil {
		u.Tiers = nil
	}
}

func parseModels(raw []byte) ([]Update, error) {
	var page struct {
		HasMore bool `json:"has_more"`
		Data    []struct {
			ID           string
			Context      int64 `json:"context_length"`
			Pricing      pricing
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
		u := Update{ID: row.ID, Context: row.Context}
		row.Pricing.apply(&u)
		if row.Parameters != nil {
			// OpenRouter documents streaming for every model.
			u.Features = []string{"streaming"}
			for _, name := range []string{"tools", "structured_outputs", "reasoning"} {
				if slices.Contains(row.Parameters, name) {
					u.Features = append(u.Features, name)
				}
			}
		}
		if slices.Contains(row.Architecture.Inputs, "image") {
			u.Features = append(u.Features, "images")
			if row.Parameters == nil {
				u.FeaturesPartial = true
			}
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
