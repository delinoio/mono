// SPDX-License-Identifier: Apache-2.0

package monitor

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func recorded(t *testing.T, s *State, at time.Time) []Alert {
	t.Helper()
	out, err := s.Execute("tenant", "monitor.get", nil, at)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var view struct{ Alerts []Alert }
	if json.Unmarshal(raw, &view) != nil || view.Alerts == nil {
		t.Fatalf("missing alerts in %s", raw)
	}
	return view.Alerts
}

func TestRecordOnlyRule(t *testing.T) {
	t.Setenv("WEBHOOKS", "[]")
	var s State
	configure := func(input string, ok bool) {
		t.Helper()
		if _, err := s.Execute("tenant", "monitor.configure", json.RawMessage(input), now); (err == nil) != ok {
			t.Fatalf("configure %s: %v", input, err)
		}
	}
	configure(`{"Rules":[{"Name":"down","Kind":"incident","Threshold":2,"MaxAttempts":3}]}`, false)
	configure(`{"Rules":[{"Name":"down","Kind":"incident","Threshold":2,"Destination":"absent","MaxAttempts":3}]}`, false)
	configure(`{"Rules":[{"Name":"down","Kind":"incident","Threshold":2},{"Name":"spend","Kind":"budget","Threshold":80}]}`, true)
	if len(recorded(t, &s, now)) != 0 {
		t.Fatal("alert without an event")
	}
	for i := range 3 {
		s.Observe(Sample{Workspace: "tenant", Provider: "p", Model: "m", Failed: true}, now.Add(time.Duration(i)*time.Second))
	}
	s.Notify("tenant", Budget, "workspace", 81, now)
	s.Notify("tenant", Budget, "workspace", 95, now)
	alerts := recorded(t, &s, now)
	if len(alerts) != 2 || alerts[0].Event.Rule.Name != "down" || alerts[0].Event.Scope != "p/m" || alerts[1].Event.Observed != 81 || alerts[1].Event.ID == "" || !alerts[1].Recorded.Equal(now) {
		t.Fatalf("unexpected alerts %+v", alerts)
	}
	if _, due := s.Claim(now.Add(time.Hour)); due || len(s.Workspaces["tenant"].Deliveries) != 0 {
		t.Fatal("recorded alert was queued for delivery")
	}
	if _, err := s.Execute("tenant", "monitor.replay", json.RawMessage(`{"ID":"`+alerts[0].Event.ID+`"}`), now); err == nil {
		t.Fatal("replayed an alert that has no delivery")
	}
	s.Claim(now.Add(29 * 24 * time.Hour))
	if len(recorded(t, &s, now)) != 2 {
		t.Fatal("alert removed before the retention period")
	}
	s.Claim(now.Add(31 * 24 * time.Hour))
	if len(recorded(t, &s, now)) != 0 {
		t.Fatal("old alert retained")
	}
}

func TestRecordedAlertsAreBounded(t *testing.T) {
	t.Parallel()
	s := State{Workspaces: map[string]*Workspace{"tenant": {Config: Config{Rules: []Rule{{Name: "spend", Kind: Budget, Threshold: 1}}}}}}
	for i := range maxAlerts + 5 {
		s.Notify("tenant", Budget, fmt.Sprint(i), 2, now)
	}
	alerts := recorded(t, &s, now)
	if len(alerts) != maxAlerts || alerts[0].Event.Scope != "5" {
		t.Fatalf("kept %d alerts from %s", len(alerts), alerts[0].Event.Scope)
	}
}
