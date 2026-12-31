// SPDX-License-Identifier: Apache-2.0

package keys

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

var start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

type args map[string]any

func command[T any](t *testing.T, s *State, action string, in args, now time.Time) T {
	t.Helper()
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	value, err := s.Execute("admin", "a", action, data, now)
	if err != nil {
		t.Fatal(action, err)
	}
	return value.(T)
}

func reload(t *testing.T, s State, secrets ...string) State {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatal("recoverable secret in snapshot")
		}
	}
	var out State
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func authenticate(t *testing.T, s *State, token, runID string, now time.Time, ok bool) Access {
	t.Helper()
	a, err := s.Authenticate(token, runID, now)
	if (ok && err != nil) || (!ok && !errors.Is(err, ErrDenied)) {
		t.Fatalf("expected allowed=%v, err=%v", ok, err)
	}
	return a
}

func TestRotateSharedLimitsAndEarlyRevocation(t *testing.T) {
	t.Parallel()
	var s State
	first := command[Issued](t, &s, "key.issue", args{"Owner": "service", "Requests": 3, "Tokens": 4, "MicroUSD": 5}, start)
	second := command[Issued](t, &s, "key.rotate", args{"KeyID": first.KeyID, "OverlapSeconds": 60}, start)
	s = reload(t, s, first.Token, second.Token)
	later := start.Add(10 * time.Second)
	a := authenticate(t, &s, first.Token, "", later, true)
	b := authenticate(t, &s, second.Token, "", later, true)
	if !reflect.DeepEqual(a, b) || a.KeyID != first.KeyID || a.Owner != "service" || a.Limits[0].Caps != (Caps{3, 4, 5}) {
		t.Fatal("different logical limits")
	}
	list := command[[]Key](t, &s, "key.list", args{}, later)
	if len(list) != 1 || !list[0].Versions[0].LastUsed.Equal(later) {
		t.Fatal("last use missing")
	}
	encoded, _ := json.Marshal(list)
	for _, sensitive := range []string{first.Token, second.Token, digest(first.Token), digest(second.Token)} {
		if bytes.Contains(encoded, []byte(sensitive)) {
			t.Fatal("credential detail leaked")
		}
	}
	third := command[Issued](t, &s, "key.rotate", args{"KeyID": first.KeyID, "OverlapSeconds": 600}, later)
	end := start.Add(time.Minute)
	authenticate(t, &s, first.Token, "", end, false)
	authenticate(t, &s, second.Token, "", end, true)
	command[*Version](t, &s, "key.revoke", args{"KeyID": first.KeyID, "VersionID": second.VersionID}, end)
	authenticate(t, &s, second.Token, "", end, false)
	authenticate(t, &s, third.Token, "", end, true)
	last := command[Issued](t, &s, "key.rotate", args{"KeyID": first.KeyID}, end)
	authenticate(t, &s, third.Token, "", end, false)
	authenticate(t, &s, last.Token, "", end, true)
}

func TestScheduledRotation(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"failed", "success", "revoked", "cancelled"} {
		t.Run(outcome, func(t *testing.T) {
			var s State
			at := start.Add(time.Minute)
			end := start.Add(time.Hour)
			old := command[Issued](t, &s, "key.issue", args{"ExpiresAt": end}, start)
			command[*Schedule](t, &s, "key.schedule", args{"KeyID": old.KeyID, "At": at, "Destination": "secret-store-1", "OverlapSeconds": 30}, start)
			if _, ok := s.BeginDelivery(start); ok {
				t.Fatal("early delivery")
			}
			d, ok := s.BeginDelivery(at)
			if !ok || d.KeyID != old.KeyID || d.Destination != "secret-store-1" {
				t.Fatal("missing delivery")
			}
			s = reload(t, s, d.Token, old.Token)
			if _, ok := s.BeginDelivery(at); ok {
				t.Fatal("duplicate delivery after restart")
			}
			authenticate(t, &s, d.Token, "", at, false)
			authenticate(t, &s, old.Token, "", at, true)
			if outcome == "revoked" || outcome == "cancelled" {
				action := "key.revoke"
				if outcome == "cancelled" {
					action = "key.cancel"
				}
				command[any](t, &s, action, args{"KeyID": old.KeyID}, at)
				if err := s.FinishDelivery(d.ID, true, at); !errors.Is(err, ErrConflict) {
					t.Fatal("late ack activated token")
				}
			} else if err := s.FinishDelivery(d.ID, outcome == "success", at); err != nil {
				t.Fatal(err)
			}
			if err := s.FinishDelivery(d.ID, true, at); !errors.Is(err, ErrConflict) {
				t.Fatal("duplicate ack accepted")
			}
			if outcome == "failed" && s.Keys[old.KeyID].Rotation.Status != Failed {
				t.Fatal("missing alert")
			}
			authenticate(t, &s, d.Token, "", at, outcome == "success")
			authenticate(t, &s, old.Token, "", at, outcome != "revoked")
			authenticate(t, &s, old.Token, "", at.Add(30*time.Second), outcome == "failed" || outcome == "cancelled")
			authenticate(t, &s, old.Token, "", end, false)
			authenticate(t, &s, d.Token, "", end, false)
		})
	}
}

func TestDerivationAndCurrentPolicy(t *testing.T) {
	t.Parallel()
	var s State
	p := command[Issued](t, &s, "key.issue", args{"Models": []string{"m1", "m2"}, "Providers": []string{"p1"}}, start)
	end := start.Add(time.Hour)
	c := command[Issued](t, &s, "key.derive", args{"KeyID": p.KeyID, "ExpiresAt": end, "Models": []string{"m1"}, "Requests": 2}, start)
	a := authenticate(t, &s, c.Token, "", start, true)
	if a.KeyID != p.KeyID || a.EphemeralID != c.KeyID || len(a.Limits) != 2 || a.Limits[0].Requests != 2 || !a.Allows("m1", "p1") || a.Allows("m2", "p1") || a.Allows("m1", "p2") {
		t.Fatal("delegation broadened")
	}
	command[*Key](t, &s, "key.update", args{"KeyID": p.KeyID, "Models": []string{"m2"}, "ExpiresAt": start.Add(time.Minute)}, start)
	s = reload(t, s, c.Token)
	a = authenticate(t, &s, c.Token, "", start, true)
	if a.Allows("m2", "p1") || a.Allows("m1", "p1") {
		t.Fatal("empty intersection grants access")
	}
	authenticate(t, &s, c.Token, "", start.Add(time.Minute), false)
	command[*Key](t, &s, "key.revoke", args{"KeyID": p.KeyID}, start)
	authenticate(t, &s, c.Token, "", start, false)
}

func TestRunLimitsStopAndTrace(t *testing.T) {
	t.Parallel()
	var s State
	p := command[Issued](t, &s, "key.issue", args{}, start)
	root := command[*Run](t, &s, "run.start", args{"KeyID": p.KeyID, "MicroUSD": 5000000}, start)
	child := command[*Run](t, &s, "run.start", args{"KeyID": p.KeyID, "ParentID": root.ID, "Runtime": "worker", "Tokens": 500}, start)
	sibling := command[*Run](t, &s, "run.start", args{"KeyID": p.KeyID, "ParentID": root.ID}, start)
	c := command[Issued](t, &s, "key.derive", args{"KeyID": p.KeyID, "RunID": child.ID, "ExpiresAt": start.Add(time.Hour)}, start)
	authenticate(t, &s, c.Token, "", start, false)
	authenticate(t, &s, c.Token, sibling.ID, start, false)
	a := authenticate(t, &s, c.Token, child.ID, start, true)
	if len(a.Limits) != 4 || a.Limits[2].Tokens != 500 || a.Limits[3].ID != root.ID || a.Limits[3].MicroUSD != 5000000 {
		t.Fatal("incorrect run ancestry")
	}
	for _, r := range []*Run{root, child, sibling} {
		if err := s.Record("a", r.ID, Event{RequestID: r.ID, Kind: "attempt", At: start, DurationMS: 10}); err != nil {
			t.Fatal(err)
		}
	}
	command[Tool](t, &s, "tool.record", args{"RunID": child.ID, "RequestID": child.ID, "CallID": "c", "Name": "send", "Outcome": "blocked", "Rule": "deny"}, start)
	stopped := command[Stop](t, &s, "run.stop", args{"RunID": root.ID}, start)
	if len(stopped.RunIDs) != 3 || !s.Runs[child.ID].ConfirmedAt.IsZero() || s.Keys[c.KeyID].RevokedAt.IsZero() {
		t.Fatal("stop did not revoke or wrongly confirmed")
	}
	for i, r := range []*Run{root, child, sibling} {
		authenticate(t, &s, p.Token, r.ID, start, false)
		event := Event{RequestID: r.ID, Kind: "request", At: start.Add(time.Second), MicroUSD: 1000000, Tokens: 50}
		if i == 0 {
			event.MicroUSD = 2000000
		}
		if err := s.Record("a", r.ID, event); err != nil {
			t.Fatal(err)
		}
		if err := s.Record("a", r.ID, event); !errors.Is(err, ErrConflict) {
			t.Fatal("duplicate usage")
		}
	}
	authenticate(t, &s, c.Token, child.ID, start, false)
	authenticate(t, &s, p.Token, "", start, true)
	command[*Run](t, &s, "run.confirm", args{"RunID": child.ID}, start.Add(time.Second))
	trace := command[Trace](t, &s, "run.get", args{"RunID": root.ID}, start)
	if len(trace.Tools) != 1 || len(trace.Timeline) != 6 || trace.Usage != (Caps{3, 150, 4000000}) || s.Runs[child.ID].ConfirmedAt.IsZero() {
		t.Fatal("wrong rollup")
	}
	s.PurgeBefore(start.Add(time.Hour), func(id string) bool { return id == child.ID })
	trace = command[Trace](t, &s, "run.get", args{"RunID": root.ID}, start)
	if len(trace.Timeline) != 2 || len(trace.Tools) != 1 || trace.Usage.MicroUSD != 4000000 {
		t.Fatal("lost pending record")
	}
}

func TestIsolationAndValidation(t *testing.T) {
	t.Parallel()
	var s State
	p := command[Issued](t, &s, "key.issue", args{"Models": []string{"m"}}, start)
	r := command[*Run](t, &s, "run.start", args{"KeyID": p.KeyID}, start)
	for _, test := range []struct {
		workspace, action string
		input             args
	}{
		{"b", "key.rotate", args{"KeyID": p.KeyID}},
		{"b", "key.revoke", args{"KeyID": p.KeyID}},
		{"b", "run.stop", args{"RunID": r.ID}},
		{"b", "run.get", args{"RunID": r.ID}},
		{"a", "key.derive", args{"KeyID": p.KeyID, "Models": []string{"other"}, "ExpiresAt": start.Add(time.Hour)}},
		{"a", "key.derive", args{"KeyID": p.KeyID}},
		{"a", "key.rotate", args{"KeyID": p.KeyID, "OverlapSeconds": -1}},
		{"a", "key.issue", args{"MicroUSD": -1}},
		{"a", "key.issue", args{"Modles": []string{"typo"}}},
		{"a", "run.confirm", args{"RunID": r.ID}},
		{"a", "tool.record", args{"RunID": r.ID, "RequestID": "unknown", "CallID": "c", "Name": "test", "Outcome": "failed"}},
	} {
		data, _ := json.Marshal(test.input)
		if _, err := s.Execute("actor", test.workspace, test.action, data, start); err == nil {
			t.Errorf("accepted %s", test.action)
		}
	}
	authenticate(t, &s, p.Token, r.ID, start, true)
}
