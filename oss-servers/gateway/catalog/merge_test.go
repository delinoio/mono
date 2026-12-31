// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

func setModel(t *testing.T, s *State, input string, now time.Time) Model {
	t.Helper()
	m, err := s.Execute("w", "model.set", json.RawMessage(input), now)
	if err != nil {
		t.Fatal(input, err)
	}
	return m.(Model)
}

func reload(t *testing.T, s *State) {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	*s = State{}
	if err := json.Unmarshal(raw, s); err != nil {
		t.Fatal(err)
	}
}

func TestManualValuesSurviveSync(t *testing.T) {
	t.Parallel()
	var s State
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	upstream := Update{
		ID: "m", InputUSD: "0.000004", OutputUSD: "0.00002", CachedUSD: "0.0000002", CacheWriteUSD: "0.000005", Context: 1000,
		Features: []string{"tools"}, Tiers: []metering.PriceTier{{AboveInput: 100, InputUSD: "0.000008", OutputUSD: "0.00004"}},
	}
	sync := func(at time.Time) Model {
		t.Helper()
		if err := s.Sync("w", "p", []Update{upstream}, at); err != nil {
			t.Fatal(err)
		}
		reload(t, &s)
		m, _ := s.Lookup("w", "p", "m")
		return m
	}
	if m := sync(now); !m.Rates().equal(upstream.Rates()) || m.Hidden != nil || m.Fields["Tiers"].Source != Provider {
		t.Fatalf("%+v", m)
	}
	set := now.Add(time.Minute)
	m := setModel(t, &s, `{"Provider":"p","ID":"m","InputUSD":"0.000001","Context":500,"Features":["images"]}`, set)
	// The list cache rates and tiers describe the replaced input rate.
	if m.InputUSD != "0.000001" || m.CachedUSD != "" || m.CacheWriteUSD != "" || m.OutputUSD != "0.00002" || len(m.Tiers) != 1 || m.Tiers[0] != (metering.PriceTier{AboveInput: 100, OutputUSD: "0.00004"}) {
		t.Fatalf("%+v", m)
	}
	upstream.InputUSD, upstream.Context, upstream.OutputUSD = "0.000005", 2000, "0.00003"
	m = sync(now.Add(time.Hour))
	if m.InputUSD != "0.000001" || m.Context != 500 || !slices.Equal(m.Features, []string{"images"}) || m.OutputUSD != "0.00003" {
		t.Fatalf("a provider sync replaced a manual value: %+v", m)
	}
	if o := m.Fields["InputUSD"]; o.Source != Manual || !o.RefreshedAt.Equal(set) || m.Fields["OutputUSD"].Source != Provider {
		t.Fatalf("%+v", m.Fields)
	}
	history := len(m.History)
	if m = sync(now.Add(2 * time.Hour)); len(m.History) != history {
		t.Fatal("an unchanged effective price extended the history")
	}
	// Clearing restores the latest provider value without another sync.
	m = setModel(t, &s, `{"Provider":"p","ID":"m","Clear":["InputUSD","Context","Features"]}`, now.Add(3*time.Hour))
	if !m.Rates().equal(upstream.Rates()) || m.Context != 2000 || !slices.Equal(m.Features, []string{"tools"}) || m.Hidden != nil || !m.Fields["InputUSD"].RefreshedAt.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("%+v", m)
	}
	last := m.History[len(m.History)-1]
	if last.CachedUSD != "0.0000002" || last.CacheWriteUSD != "0.000005" || len(last.Tiers) != 1 {
		t.Fatalf("history omits rates: %+v", last)
	}
	// A manual value without a provider value becomes unknown again.
	setModel(t, &s, `{"Provider":"p","ID":"m","Replacement":"next"}`, now.Add(4*time.Hour))
	if m = setModel(t, &s, `{"Provider":"p","ID":"m","Clear":["Replacement"]}`, now.Add(4*time.Hour)); m.Replacement != "" || m.Fields["Replacement"].Source != "" {
		t.Fatalf("%+v", m)
	}
	// Clearing never removes a provider value.
	if m = setModel(t, &s, `{"Provider":"p","ID":"m","Clear":["OutputUSD"]}`, now.Add(5*time.Hour)); m.OutputUSD != "0.00003" {
		t.Fatalf("%+v", m)
	}
}

func TestInvalidModelEdits(t *testing.T) {
	t.Parallel()
	var s State
	for _, input := range []string{
		`{"Provider":"p","ID":"m","Clear":["Unknown"]}`,
		`{"Provider":"p","ID":"m","Clear":["ID"]}`,
		`{"Provider":"p","ID":"m","Clear":["Context","Context"]}`,
		`{"Provider":"p","ID":"m","InputUSD":"1","Clear":["InputUSD"]}`,
		`{"Provider":"p","ID":"m","CachedUSD":"-1"}`,
		`{"Provider":"p","ID":"m","CacheWriteUSD":"1e-6"}`,
		`{"Provider":"p","ID":"m","Tiers":[{"AboveInput":0,"InputUSD":"1"}]}`,
		`{"Provider":"p","ID":"m","Tiers":[{"AboveInput":10,"InputUSD":"x"}]}`,
	} {
		if _, err := s.Execute("w", "model.set", json.RawMessage(input), time.Now()); !errors.Is(err, ErrInvalid) {
			t.Error(input, err)
		}
	}
	if _, ok := s.Lookup("w", "p", "m"); ok {
		t.Fatal("an invalid edit changed the inventory")
	}
}

func TestFillKeepsRouteRates(t *testing.T) {
	t.Parallel()
	list := Rates{InputUSD: "4", OutputUSD: "20", CachedUSD: "0.4", CacheWriteUSD: "5", Tiers: []metering.PriceTier{{AboveInput: 10, InputUSD: "8", OutputUSD: "40", CachedUSD: "0.8", CacheWriteUSD: "10"}}}
	for name, tc := range map[string]struct{ route, want metering.Price }{
		"empty":        {metering.Price{}, metering.Price{InputUSD: "4", OutputUSD: "20", CachedUSD: "0.4", CacheWriteUSD: "5", Tiers: list.Tiers}},
		"free":         {metering.Price{Free: true}, metering.Price{Free: true}},
		"both rates":   {metering.Price{InputUSD: "0", OutputUSD: "0"}, metering.Price{InputUSD: "0", OutputUSD: "0"}},
		"output only":  {metering.Price{OutputUSD: "1"}, metering.Price{InputUSD: "4", OutputUSD: "1", CachedUSD: "0.4", CacheWriteUSD: "5", Tiers: []metering.PriceTier{{AboveInput: 10, InputUSD: "8", CachedUSD: "0.8", CacheWriteUSD: "10"}}}},
		"input only":   {metering.Price{InputUSD: "1"}, metering.Price{InputUSD: "1", OutputUSD: "20", Tiers: []metering.PriceTier{{AboveInput: 10, OutputUSD: "40"}}}},
		"cache read":   {metering.Price{CachedUSD: "3"}, metering.Price{InputUSD: "4", OutputUSD: "20", CachedUSD: "3", CacheWriteUSD: "5", Tiers: []metering.PriceTier{{AboveInput: 10, InputUSD: "8", OutputUSD: "40", CachedUSD: "3", CacheWriteUSD: "10"}}}},
		"route's tier": {metering.Price{Tiers: []metering.PriceTier{{AboveInput: 5, InputUSD: "9"}}}, metering.Price{InputUSD: "4", OutputUSD: "20", CachedUSD: "0.4", CacheWriteUSD: "5", Tiers: []metering.PriceTier{{AboveInput: 5, InputUSD: "9"}}}},
	} {
		got, _ := json.Marshal(list.Fill(tc.route))
		want, _ := json.Marshal(tc.want)
		if string(got) != string(want) {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
	if list.Tiers[0].CachedUSD != "0.8" {
		t.Fatal("a route changed the shared catalog")
	}
}

func TestFetchCacheAndTierRates(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data":[
			{"id":"tiered","pricing":{"prompt":"0.000002","completion":"0.00001","input_cache_read":"0.0000002","input_cache_write":"0.0000025","overrides":[
				{"utc_start":0,"utc_end":100,"prompt":"0.000001"},
				{"min_prompt_tokens":500,"prompt":"0.000006"},
				{"min_prompt_tokens":272000,"utc_days":["monday"],"prompt":"0.000001"},
				{"min_prompt_tokens":200,"prompt":"0.000004","completion":"0.000015","input_cache_read":"0.0000004"}]}},
			{"id":"unfamiliar","pricing":{"prompt":"0.1","completion":"0.2","input_cache_read":{"tokens":1},"input_cache_write":"-1","overrides":{"any":true}}}]}`)
	}))
	defer server.Close()
	models, err := Fetch(t.Context(), server.Client(), server.URL, "")
	if err != nil || len(models) != 2 {
		t.Fatal(models, err)
	}
	want := []metering.PriceTier{
		{AboveInput: 200, InputUSD: "0.000004", OutputUSD: "0.000015", CachedUSD: "0.0000004", CacheWriteUSD: "0.0000025"},
		{AboveInput: 500, InputUSD: "0.000006", OutputUSD: "0.00001", CachedUSD: "0.0000002", CacheWriteUSD: "0.0000025"},
	}
	if m := models[0]; m.CachedUSD != "0.0000002" || m.CacheWriteUSD != "0.0000025" || !slices.Equal(m.Tiers, want) {
		t.Fatalf("%+v", m)
	}
	if m := models[1]; m.InputUSD != "0.1" || m.CachedUSD != "" || m.CacheWriteUSD != "" || m.Tiers != nil {
		t.Fatalf("%+v", m)
	}
}
