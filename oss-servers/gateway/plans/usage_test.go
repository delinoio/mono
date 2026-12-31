// SPDX-License-Identifier: Apache-2.0

package plans

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func answer(status int, contentType, body string) *http.Client {
	return &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
		h := http.Header{"Content-Type": {contentType}, "Location": {"https://example.org"}}
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
}

func openCode(rolling, weekly, monthly string) string {
	return fmt.Sprintf(`{"usage":{"rolling":%s,"weekly":%s,"monthly":%s}}`, rolling, weekly, monthly)
}

func TestOpenCodeGo(t *testing.T) {
	t.Parallel()
	later := time.Now().Add(3 * time.Hour).UTC().Truncate(time.Millisecond)
	meter := func(status, percent string, at time.Time) string {
		return fmt.Sprintf(`{"status":%q,"percent":%s,"resetsAt":%q}`, status, percent, at.Format("2006-01-02T15:04:05.000Z"))
	}
	ok := meter("ok", "30", later)
	var sent *http.Request
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		sent = r
		return answer(200, "application/json; charset=utf-8", openCode(ok, meter("rate-limited", "99", later), ok)).Transport.RoundTrip(r)
	})}
	got, err := OpenCodeGo.Fetch(t.Context(), client, "secret")
	if err != nil || len(got) != 3 || got[0].Kind != FiveHour || *got[0].PercentUsed != 30 || got[0].Blocks || !got[0].ResetsAt.Equal(later) || got[0].Source != Official {
		t.Fatalf("%v %+v", err, got)
	}
	if !got[1].Blocks || !got[1].Spent() || got[1].Kind != Weekly {
		t.Fatalf("%+v", got[1])
	}
	if sent.URL.String() != "https://opencode.ai/inference/go/v1/usage" || sent.Method != "GET" || sent.Header.Get("Authorization") != "Bearer secret" {
		t.Fatal(sent.URL, sent.Header)
	}
	for name, client := range map[string]*http.Client{
		"redirect":         answer(302, "application/json", "{}"),
		"outage":           answer(500, "application/json", openCode(ok, ok, ok)),
		"HTML":             answer(200, "text/html", openCode(ok, ok, ok)),
		"no JSON":          answer(200, "application/json", "<html>"),
		"empty":            answer(200, "application/json", "{}"),
		"too large":        answer(200, "application/json", openCode(ok, ok, ok)+strings.Repeat(" ", maxReport)),
		"missing window":   answer(200, "application/json", openCode(ok, "null", ok)),
		"no percent":       answer(200, "application/json", openCode(ok, `{"status":"ok","resetsAt":"2030-01-01T00:00:00Z"}`, ok)),
		"unknown status":   answer(200, "application/json", openCode(ok, meter("new", "1", later), ok)),
		"negative percent": answer(200, "application/json", openCode(ok, meter("ok", "-1", later), ok)),
		"large percent":    answer(200, "application/json", openCode(ok, meter("ok", "101", later), ok)),
		"no time":          answer(200, "application/json", openCode(ok, `{"status":"ok","percent":1}`, ok)),
		"no plausible end": answer(200, "application/json", openCode(ok, meter("ok", "1", later.AddDate(2, 0, 0)), ok)),
		"old end":          answer(200, "application/json", openCode(ok, meter("ok", "1", later.AddDate(0, 0, -2)), ok)),
	} {
		if got, err := OpenCodeGo.Fetch(t.Context(), client, "secret"); !errors.Is(err, ErrUnavailable) || got != nil {
			t.Errorf("%s: %v %+v", name, err, got)
		}
	}
	if _, err := OpenCodeGo.Fetch(t.Context(), answer(401, "application/json", "{}"), "secret"); !errors.Is(err, ErrRejected) {
		t.Fatal(err)
	}
	if _, err := OpenCodeGo.Fetch(t.Context(), answer(403, "application/json", "{}"), "secret"); !errors.Is(err, ErrNotCovered) {
		t.Fatal(err)
	}
}

func TestMiniMaxPlan(t *testing.T) {
	t.Parallel()
	end := time.Now().Add(4 * time.Hour).UnixMilli()
	body := func(code, interval, weekly int, percent string) string {
		return fmt.Sprintf(`{"model_remains":[{"model_name":"general","current_interval_used_percent":%q,"current_interval_status":%d,"end_time":%d,"current_weekly_used_percent":"19%%","current_weekly_status":%d,"weekly_end_time":%d}],"base_resp":{"status_code":%d}}`, percent, interval, end, weekly, end, code)
	}
	fetch := func(body string) ([]Reading, error) {
		return MiniMaxPlan.Fetch(t.Context(), answer(200, "application/json", body), "secret")
	}
	got, err := fetch(body(0, 1, 1, "8%"))
	if err != nil || len(got) != 2 || *got[0].PercentUsed != 8 || *got[1].PercentUsed != 19 || got[1].ResetsAt.UnixMilli() != end {
		t.Fatalf("%v %+v", err, got)
	}
	// Some models do not count toward the five-hour window.
	if got, err := fetch(body(0, 2, 1, "8%")); err != nil || !got[0].Spent() || got[0].Blocks {
		t.Fatalf("%v %+v", err, got)
	}
	if got, err := fetch(body(0, 1, 2, "8%")); err != nil || !got[1].Spent() || !got[1].Blocks {
		t.Fatalf("%v %+v", err, got)
	}
	if got, err := fetch(body(0, 3, 1, "")); err != nil || len(got) != 1 || got[0].Kind != Weekly {
		t.Fatalf("%v %+v", err, got)
	}
	for code, want := range map[int]error{1016: ErrRejected, 1003: ErrNotCovered, 1000: ErrUnavailable} {
		if _, err := fetch(body(code, 1, 1, "8%")); !errors.Is(err, want) {
			t.Errorf("%d: %v", code, err)
		}
	}
	for _, invalid := range []string{"{}", `{"base_resp":{"status_code":0}}`, body(0, 1, 1, "8"), body(0, 1, 1, "NaN%"), body(0, 1, 1, "101%"), body(0, 9, 1, "8%")} {
		if got, err := fetch(invalid); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: %v %+v", invalid, err, got)
		}
	}
}
