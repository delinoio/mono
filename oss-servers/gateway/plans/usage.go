// SPDX-License-Identifier: Apache-2.0

package plans

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

// Source tells who measured the use of a window.
type Source string

const (
	// Official is the answer of a documented vendor API.
	Official Source = "official"
	// Estimated is the use through this gateway at list prices. It misses the
	// use of the account elsewhere, so it must never block an account.
	Estimated Source = "estimated"
)

func (Source) EnumValues() []string { return schema.Names(Official, Estimated) }

// Reading is the use of one window at one time.
type Reading struct {
	Kind Kind
	// PercentUsed is null when the limit is not known.
	PercentUsed *float64
	ResetsAt    *time.Time
	Source      Source
	ObservedAt  time.Time
	// Blocks is true when the vendor refuses all requests until ResetsAt.
	Blocks bool `json:",omitempty"`
}

// Current reports whether the window of the reading has not ended.
func (r Reading) Current(now time.Time) bool { return r.ResetsAt != nil && now.Before(*r.ResetsAt) }

// Spent reports that nothing remains in the window.
func (r Reading) Spent() bool { return r.PercentUsed != nil && *r.PercentUsed >= 100 }

var (
	// ErrRejected means that the vendor does not accept the key.
	ErrRejected = errors.New("the vendor rejected the key")
	// ErrNotCovered means that the key is valid and has no such plan.
	ErrNotCovered = errors.New("the key has no plan with a usage report")
	// ErrUnavailable means that no usable answer arrived.
	ErrUnavailable = errors.New("the usage report is not available")
)

// Reporter reads one documented usage API. The URL is a constant, so a provider
// setting can never direct a key to another host.
type Reporter struct {
	URL   string
	parse func(status int, body []byte, now time.Time) ([]Reading, error)
}

const (
	maxReport     = 64 << 10
	reportTimeout = 10 * time.Second
	// maxReset bounds a reset time that a vendor reports.
	maxReset = 32 * 24 * time.Hour
)

// Fetch sends one bounded request without redirects. Its errors contain no part
// of the answer. client is nil outside tests.
func (r Reporter) Fetch(ctx context.Context, client *http.Client, key string) ([]Reading, error) {
	ctx, cancel := context.WithTimeout(ctx, reportTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL, nil)
	if err != nil {
		return nil, ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "delino-gateway")
	bounded := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if client != nil {
		bounded.Transport = client.Transport
	}
	resp, err := bounded.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReport+1))
	if err != nil || len(body) > maxReport {
		return nil, ErrUnavailable
	}
	switch resp.StatusCode {
	case http.StatusOK:
		if media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err != nil || media != "application/json" {
			return nil, ErrUnavailable
		}
	case http.StatusUnauthorized:
		return nil, ErrRejected
	case http.StatusForbidden:
		return nil, ErrNotCovered
	default:
		return nil, ErrUnavailable
	}
	return r.parse(resp.StatusCode, body, time.Now().UTC())
}

func reading(kind Kind, percent float64, resets, now time.Time, blocks bool) (Reading, error) {
	if !(percent >= 0 && percent <= 100) || !resets.After(now.Add(-time.Hour)) || resets.After(now.Add(maxReset)) {
		return Reading{}, ErrUnavailable
	}
	resets = resets.UTC()
	return Reading{Kind: kind, PercentUsed: &percent, ResetsAt: &resets, Source: Official, ObservedAt: now, Blocks: blocks}, nil
}

// OpenCodeGo reads https://opencode.ai/docs/console/go#usage. A window with the
// status rate-limited stops all paid models of the plan.
var OpenCodeGo = Reporter{URL: "https://opencode.ai/inference/go/v1/usage", parse: parseOpenCodeGo}

func parseOpenCodeGo(_ int, body []byte, now time.Time) ([]Reading, error) {
	type meter struct {
		Status   string    `json:"status"`
		Percent  *float64  `json:"percent"`
		ResetsAt time.Time `json:"resetsAt"`
	}
	var in struct {
		Usage struct{ Rolling, Weekly, Monthly *meter } `json:"usage"`
	}
	if json.Unmarshal(body, &in) != nil {
		return nil, ErrUnavailable
	}
	var out []Reading
	for _, item := range []struct {
		kind  Kind
		meter *meter
	}{{FiveHour, in.Usage.Rolling}, {Weekly, in.Usage.Weekly}, {Monthly, in.Usage.Monthly}} {
		m := item.meter
		if m == nil || m.Percent == nil || m.Status != "ok" && m.Status != "rate-limited" {
			return nil, ErrUnavailable
		}
		limited := m.Status == "rate-limited"
		if limited {
			*m.Percent = 100
		}
		r, err := reading(item.kind, *m.Percent, m.ResetsAt, now, limited)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// MiniMaxPlan reads https://platform.minimax.io/docs/m-plan/usage-rules. Some
// models do not count toward the five-hour window and still work after it is
// used. Only the weekly window therefore stops the account.
var MiniMaxPlan = Reporter{URL: "https://api.minimax.io/backend/account/token_plan/remains_percent", parse: parseMiniMax}

func parseMiniMax(_ int, body []byte, now time.Time) ([]Reading, error) {
	const (
		succeeded, notAllowed, invalidKey = 0, 1003, 1016
		active, exhausted, unlimited      = 1, 2, 3
	)
	var in struct {
		Base *struct {
			Code int `json:"status_code"`
		} `json:"base_resp"`
		Pools []struct {
			Name           string `json:"model_name"`
			Interval       string `json:"current_interval_used_percent"`
			IntervalStatus int    `json:"current_interval_status"`
			IntervalEnd    int64  `json:"end_time"`
			Weekly         string `json:"current_weekly_used_percent"`
			WeeklyStatus   int    `json:"current_weekly_status"`
			WeeklyEnd      int64  `json:"weekly_end_time"`
		} `json:"model_remains"`
	}
	if json.Unmarshal(body, &in) != nil || in.Base == nil {
		return nil, ErrUnavailable
	}
	switch in.Base.Code {
	case succeeded:
	case notAllowed:
		return nil, ErrNotCovered
	case invalidKey:
		return nil, ErrRejected
	default:
		return nil, ErrUnavailable
	}
	for _, p := range in.Pools {
		if p.Name != "general" {
			continue
		}
		var out []Reading
		for _, item := range []struct {
			kind    Kind
			percent string
			status  int
			end     int64
		}{{FiveHour, p.Interval, p.IntervalStatus, p.IntervalEnd}, {Weekly, p.Weekly, p.WeeklyStatus, p.WeeklyEnd}} {
			number, ok := strings.CutSuffix(item.percent, "%")
			percent, err := strconv.ParseFloat(number, 64)
			switch {
			case item.status == unlimited:
				continue
			case !ok || err != nil || item.status != active && item.status != exhausted:
				return nil, ErrUnavailable
			case item.status == exhausted:
				percent = 100
			}
			r, err := reading(item.kind, percent, time.UnixMilli(item.end), now, item.kind == Weekly && item.status == exhausted)
			if err != nil {
				return nil, err
			}
			out = append(out, r)
		}
		return out, nil
	}
	return nil, ErrUnavailable
}
