// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/delinoio/gateway/servers/delino-gateway/metering"
)

type billingSource struct {
	Workspace, Provider, Account, Project, TokenEnv string
	Days, IntervalMinutes                           int
}

var errStatement = errors.New("provider statement unavailable")

func billingSources(raw string, retention time.Duration) ([]billingSource, error) {
	var sources []billingSource
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&sources) != nil || d.Decode(new(any)) != io.EOF || len(sources) == 0 {
		return nil, errInvalid
	}
	seen := map[[3]string]bool{}
	for _, src := range sources {
		id := [3]string{src.Workspace, src.Provider, src.Account}
		if seen[id] || !settingName(src.Workspace) || !settingName(src.Provider) || strings.Contains(src.Provider, "/") || !settingName(src.Account) || !settingName(src.Project) ||
			!strings.HasPrefix(src.TokenEnv, "DELINO_GATEWAY_STORE_") || os.Getenv(src.TokenEnv) == "" ||
			src.Days < 1 || src.Days > 31 || retention < time.Duration(src.Days+1)*24*time.Hour ||
			src.IntervalMinutes < 15 || src.IntervalMinutes > 1440 {
			return nil, errInvalid
		}
		seen[id] = true
	}
	return sources, nil
}

// One complete UTC day and one project produce at most one grouped total.
// Never interpret a missing bucket, partial page or missing amount as zero.
func (src billingSource) fetch(ctx context.Context, client *http.Client, from time.Time) (int64, error) {
	token := os.Getenv(src.TokenEnv)
	if token == "" {
		return 0, errStatement
	}
	to := from.Add(24 * time.Hour)
	q := url.Values{"start_time": {strconv.FormatInt(from.Unix(), 10)}, "end_time": {strconv.FormatInt(to.Unix(), 10)}, "project_ids": {src.Project}, "group_by": {"project_id"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.openai.com/v1/organization/costs?"+q.Encode(), nil)
	if err != nil {
		return 0, errStatement
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return 0, errStatement
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, errStatement
	}
	var page struct {
		Object string
		More   *bool `json:"has_more"`
		Data   []struct {
			Object  string
			Start   int64 `json:"start_time"`
			End     int64 `json:"end_time"`
			Results []struct {
				Object  string
				Project string `json:"project_id"`
				Amount  struct {
					Currency string
					Value    json.Number
				}
			}
		}
	}
	const limit = 1 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(b) > limit || json.Unmarshal(b, &page) != nil || page.Object != "page" || page.More == nil || *page.More || len(page.Data) != 1 {
		return 0, errStatement
	}
	bucket := page.Data[0]
	if bucket.Object != "bucket" || bucket.Start != from.Unix() || bucket.End != to.Unix() || len(bucket.Results) != 1 {
		return 0, errStatement
	}
	row := bucket.Results[0]
	if row.Object != "organization.costs.result" || row.Project != src.Project || !strings.EqualFold(row.Amount.Currency, "USD") || row.Amount.Value == "" {
		return 0, errStatement
	}
	cost, ok := metering.Cost(metering.Usage{ChargeUSD: row.Amount.Value.String()}, metering.Price{})
	if !ok {
		return 0, errStatement
	}
	return cost, nil
}

func (g *gateway) claimBilling(s *state, now time.Time) (billingSource, metering.Statement, bool) {
	// Select and claim in one transaction. When work backs up, an early
	// account can become due again before later accounts get their turn.
	var selected billingSource
	var statement metering.Statement
	var oldest time.Time
	today := now.UTC().Truncate(24 * time.Hour)
	for _, src := range g.billing {
		sp := s.Spaces[src.Workspace]
		if sp == nil || strings.TrimSuffix(sp.Config.Providers[src.Provider].BaseURL, "/") != "https://api.openai.com" {
			continue
		}
		for day := 1; day <= src.Days; day++ {
			from := today.AddDate(0, 0, -day)
			st := metering.Statement{Account: src.Provider + "/" + src.Account, Provider: src.Provider, Currency: "USD", From: from, To: from.Add(24 * time.Hour)}
			interval := time.Duration(src.IntervalMinutes) * time.Minute
			last, due := s.Usage.StatementDue(src.Workspace, st, now, interval)
			if !due {
				continue
			}
			if last.IsZero() {
				return src, st, s.Usage.ClaimStatement(src.Workspace, st, now, interval)
			}
			if oldest.IsZero() || last.Before(oldest) {
				selected, statement, oldest = src, st, last
			}
		}
	}
	if oldest.IsZero() {
		return billingSource{}, metering.Statement{}, false
	}
	return selected, statement, s.Usage.ClaimStatement(selected.Workspace, statement, now, time.Duration(selected.IntervalMinutes)*time.Minute)
}

func (g *gateway) syncBilling(ctx context.Context) error {
	var src billingSource
	var st metering.Statement
	var due bool
	now := time.Now().UTC()
	err := g.db.Update(ctx, func(s *state) error { src, st, due = g.claimBilling(s, now); return nil })
	if err != nil || !due {
		return err
	}
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	amount, fetchErr := src.fetch(ctx, client, st.From)
	err = g.db.Update(ctx, func(s *state) error {
		sp := s.Spaces[src.Workspace]
		if sp == nil || strings.TrimSuffix(sp.Config.Providers[src.Provider].BaseURL, "/") != "https://api.openai.com" {
			return nil
		}
		st.MicroUSD = amount
		finished := time.Now().UTC()
		if st.From.Before(finished.Add(-g.usageTTL)) {
			return nil
		}
		if err := s.Usage.FinishStatement(src.Workspace, st, now, finished, fetchErr == nil); err != nil {
			return err
		}
		outcome := "success"
		if fetchErr != nil {
			outcome = "unavailable"
		}
		s.Audit = append(s.Audit, audit{At: finished, ID: newID(), Workspace: src.Workspace, Actor: "scheduler", Action: "billing.sync", Target: src.Provider, Outcome: outcome})
		return nil
	})
	if err != nil {
		return err
	}
	return fetchErr
}
