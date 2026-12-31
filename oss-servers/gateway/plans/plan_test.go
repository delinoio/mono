// SPDX-License-Identifier: Apache-2.0

package plans

import (
	"errors"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

func at(t *testing.T, value string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestValidate(t *testing.T) {
	t.Parallel()
	valid := Plan{Name: "Go", FeeUSD: "13.99", CycleMonths: 12, CycleStart: time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC), Windows: []Window{
		{Kind: FiveHour, Anchor: FirstUse, LimitUSD: "2"}, {Kind: Weekly, Anchor: Calendar, TimeZone: "Asia/Seoul"}, {Kind: Monthly, Anchor: Cycle},
	}}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for field, p := range map[string]Plan{
		"/Name":               {Name: "a\nb"},
		"/FeeUSD":             {FeeUSD: "-1"},
		"/CycleMonths":        {CycleMonths: 37},
		"/CycleStart":         {CycleStart: time.Unix(0, 0)},
		"/Windows/0/Kind":     {Windows: []Window{{Kind: "hourly", Anchor: FirstUse}}},
		"/Windows/1/Kind":     {Windows: []Window{{Kind: Daily, Anchor: Rolling}, {Kind: Daily, Anchor: Calendar}}},
		"/Windows/0/Anchor":   {Windows: []Window{{Kind: Daily}}},
		"/Windows/0/LimitUSD": {Windows: []Window{{Kind: Daily, Anchor: Rolling, LimitUSD: "0.0"}}},
		"/Windows/0/TimeZone": {Windows: []Window{{Kind: Daily, Anchor: Calendar, TimeZone: "Mars/Base"}}},
	} {
		var problem *schema.Error
		if err := p.Validate(); !errors.As(err, &problem) || problem.Field != field {
			t.Errorf("%s: %v", field, err)
		}
	}
	for _, w := range []Window{{Kind: FiveHour, Anchor: Calendar}, {Kind: Weekly, Anchor: Cycle}, {Kind: Daily, Anchor: Rolling, TimeZone: "UTC"}, {Kind: Daily, Anchor: Calendar, TimeZone: "Local"}} {
		if (Plan{Windows: []Window{w}}).Validate() == nil {
			t.Errorf("accepted %+v", w)
		}
	}
}

func TestBillingCycles(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		start, now string
		months     int
		from, to   string
	}{
		{"2026-01-15T00:00:00Z", "2026-12-25T10:00:00Z", 0, "2026-12-15T00:00:00Z", "2027-01-15T00:00:00Z"},
		// The boundary itself belongs to the next cycle.
		{"2026-01-15T00:00:00Z", "2026-02-15T00:00:00Z", 1, "2026-02-15T00:00:00Z", "2026-03-15T00:00:00Z"},
		{"2026-01-15T00:00:00Z", "2026-02-14T23:59:59Z", 1, "2026-01-15T00:00:00Z", "2026-02-15T00:00:00Z"},
		// A short month neither skips a cycle nor moves the following ones.
		{"2026-01-31T00:00:00Z", "2026-02-28T12:00:00Z", 1, "2026-02-28T00:00:00Z", "2026-03-31T00:00:00Z"},
		{"2026-01-31T00:00:00Z", "2028-02-29T12:00:00Z", 1, "2028-02-29T00:00:00Z", "2028-03-31T00:00:00Z"},
		// A renewal date in the future identifies the same cycle.
		{"2027-01-31T00:00:00Z", "2026-12-25T00:00:00Z", 1, "2026-11-30T00:00:00Z", "2026-12-31T00:00:00Z"},
		{"2027-01-31T00:00:00Z", "2026-10-31T00:00:00Z", 3, "2026-10-31T00:00:00Z", "2027-01-31T00:00:00Z"},
		{"2027-01-31T00:00:00Z", "2026-10-01T00:00:00Z", 3, "2026-07-31T00:00:00Z", "2026-10-31T00:00:00Z"},
		// The offset of the start decides the day.
		{"2026-01-01T00:00:00+09:00", "2026-01-31T15:00:00Z", 1, "2026-01-31T15:00:00Z", "2026-02-28T15:00:00Z"},
		{"2026-01-15T00:00:00Z", "2026-12-25T10:00:00Z", 12, "2026-01-15T00:00:00Z", "2027-01-15T00:00:00Z"},
	} {
		p := Plan{CycleStart: at(t, tc.start), CycleMonths: tc.months}
		from, to, known := p.Billing(at(t, tc.now))
		if !known || !from.Equal(at(t, tc.from)) || !to.Equal(at(t, tc.to)) {
			t.Errorf("%s at %s: %s to %s", tc.start, tc.now, from, to)
		}
	}
	if _, _, known := (Plan{}).Billing(time.Now()); known {
		t.Fatal("a plan without a start has a cycle")
	}
}

func TestCalendarWindows(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		w             Window
		now, from, to string
	}{
		{Window{Kind: Weekly}, "2026-12-25T10:00:00Z", "2026-12-21T00:00:00Z", "2026-12-28T00:00:00Z"},
		{Window{Kind: Weekly}, "2026-12-27T23:59:59Z", "2026-12-21T00:00:00Z", "2026-12-28T00:00:00Z"},
		{Window{Kind: Weekly}, "2026-12-28T00:00:00Z", "2026-12-28T00:00:00Z", "2027-01-04T00:00:00Z"},
		{Window{Kind: Weekly, TimeZone: "Asia/Seoul"}, "2026-12-27T15:00:00Z", "2026-12-27T15:00:00Z", "2027-01-03T15:00:00Z"},
		{Window{Kind: Daily, TimeZone: "Asia/Seoul"}, "2026-12-25T14:59:59Z", "2026-12-24T15:00:00Z", "2026-12-25T15:00:00Z"},
		// The clock changes twice a year, so the day has 23 or 25 hours.
		{Window{Kind: Daily, TimeZone: "America/New_York"}, "2026-03-08T12:00:00Z", "2026-03-08T05:00:00Z", "2026-03-09T04:00:00Z"},
		{Window{Kind: Daily, TimeZone: "America/New_York"}, "2026-11-01T12:00:00Z", "2026-11-01T04:00:00Z", "2026-11-02T05:00:00Z"},
		{Window{Kind: Monthly}, "2026-12-31T23:00:00Z", "2026-12-01T00:00:00Z", "2027-01-01T00:00:00Z"},
	} {
		tc.w.Anchor = Calendar
		from, to, known := Plan{}.Bounds(tc.w, nil, at(t, tc.now))
		if !known || !from.Equal(at(t, tc.from)) || !to.Equal(at(t, tc.to)) {
			t.Errorf("%+v at %s: %s to %s", tc.w, tc.now, from, to)
		}
	}
}

func TestBegan(t *testing.T) {
	t.Parallel()
	seoul, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Fatal(err)
	}
	york, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		window    Window
		end, want time.Time
	}{
		"month in a zone":   {Window{Kind: Monthly, Anchor: Calendar, TimeZone: "Asia/Seoul"}, time.Date(2026, 3, 1, 0, 0, 0, 0, seoul), time.Date(2026, 2, 1, 0, 0, 0, 0, seoul)},
		"cycle":             {Window{Kind: Monthly, Anchor: Cycle}, time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC), time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)},
		"day of 23 hours":   {Window{Kind: Daily, Anchor: Calendar, TimeZone: "America/New_York"}, time.Date(2026, 3, 9, 0, 0, 0, 0, york), time.Date(2026, 3, 8, 0, 0, 0, 0, york)},
		"week":              {Window{Kind: Weekly, Anchor: Calendar}, time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC), time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)},
		"30 days after use": {Window{Kind: Monthly, Anchor: FirstUse}, time.Date(2026, 3, 31, 0, 0, 0, 0, time.UTC), time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)},
	} {
		if got := tc.window.Began(tc.end.UTC()); !got.Equal(tc.want) {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestFirstUseWindows(t *testing.T) {
	t.Parallel()
	p := Plan{Windows: []Window{{Kind: FiveHour, Anchor: FirstUse}, {Kind: Weekly, Anchor: Rolling}}}
	w, now := p.Windows[0], at(t, "2026-12-25T10:00:00Z")
	if _, _, known := p.Bounds(w, nil, now); known {
		t.Fatal("a window began before the first request")
	}
	starts := p.Use(nil, now)
	starts = p.Use(starts, now.Add(5*time.Hour-1))
	from, to, known := p.Bounds(w, starts, now.Add(5*time.Hour-1))
	if !known || !from.Equal(now) || !to.Equal(now.Add(5*time.Hour)) {
		t.Fatal(from, to, known)
	}
	// The next request starts a new window, not the end of the previous one.
	if _, _, known := p.Bounds(w, starts, to); known {
		t.Fatal("a window outlived its length")
	}
	starts = p.Use(starts, now.Add(8*time.Hour))
	if from, _, _ := p.Bounds(w, starts, now.Add(9*time.Hour)); !from.Equal(now.Add(8 * time.Hour)) {
		t.Fatal(from)
	}
	if len(starts) != 1 || (Plan{}).Use(starts, now) != nil {
		t.Fatal("kept the start of a window that the plan does not have", starts)
	}
	if from, to, known := p.Bounds(p.Windows[1], nil, now); !known || !to.IsZero() || !from.Equal(now.AddDate(0, 0, -7)) {
		t.Fatal(from, to)
	}
}
