// SPDX-License-Identifier: Apache-2.0

package monitor

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/google/uuid"
)

type Event struct {
	ID, Workspace, Scope string
	Rule                 Rule
	Start                time.Time
	End                  time.Time `json:",omitzero"`
	Baseline, Observed   float64
}

type Delivery struct {
	Event        Event
	Attempts     int
	Next         time.Time
	Held         bool
	Acknowledged time.Time `json:",omitzero"`
	Lease        string    `json:",omitempty"`
}

type endpoint struct {
	Workspace, Name, URL, Secret string
}

// Only installation operators can provision an endpoint. Workspace admins
// reference its local name, never a URL or signing credential.
func lookup(workspace, destination string) (endpoint, bool) {
	var all []endpoint
	if decode([]byte(os.Getenv("DELINO_GATEWAY_WEBHOOKS")), &all) != nil {
		return endpoint{}, false
	}
	var selected endpoint
	for _, e := range all {
		if e.Workspace != workspace || e.Name != destination {
			continue
		}
		u, err := url.Parse(e.URL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" ||
			len(e.Secret) < 32 || selected.URL != "" {
			return endpoint{}, false
		}
		selected = e
	}
	return selected, selected.URL != ""
}

func validTarget(workspace, destination string, attempts int) bool {
	if workspace == "" || destination == "" || attempts < 1 || attempts > 20 {
		return false
	}
	_, ok := lookup(workspace, destination)
	return ok
}

func (w *Workspace) enqueue(rule Rule, e Event, now time.Time) {
	for _, d := range w.Deliveries {
		old := d.Event
		if old.Rule.Name == rule.Name && old.Rule.Kind == rule.Kind && old.Rule.Destination == rule.Destination &&
			old.Scope == e.Scope && (rule.Kind == RuntimeStop || old.Start.Equal(e.Start)) {
			return
		}
	}
	e.Rule = rule
	e.ID = uuid.Must(uuid.NewV7()).String()
	w.Deliveries = append(w.Deliveries, Delivery{Event: e, Next: now})
}

// Stop enqueues a request for a registered runtime. HTTP success is delivery
// acknowledgement only. Runtime termination needs separate confirmation.
func (s *State) Stop(workspace, endpoint, runID string, maxAttempts int, now time.Time) error {
	if runID == "" || !validTarget(workspace, endpoint, maxAttempts) {
		return errConfig
	}
	s.workspace(workspace).enqueue(Rule{Name: "stop", Kind: RuntimeStop, Destination: endpoint, MaxAttempts: maxAttempts}, Event{Workspace: workspace, Scope: runID, Start: now}, now)
	return nil
}

type Job struct {
	Event Event
	lease string
}

// Claim persists a bounded lease before network I/O. An interrupted request may
// be delivered again with the same event ID. Receivers must deduplicate that ID.
func (s *State) Claim(now time.Time) (Job, bool) {
	for _, w := range s.Workspaces {
		w.purge(now)
		for i := range w.Deliveries {
			d := &w.Deliveries[i]
			if d.Held || !d.Acknowledged.IsZero() || now.Before(d.Next) {
				continue
			}
			if d.Attempts >= d.Event.Rule.MaxAttempts {
				d.hold()
				continue
			}
			d.Attempts++
			d.Next = now.Add(30 * time.Second)
			d.Lease = uuid.Must(uuid.NewV7()).String()
			return Job{Event: d.Event, lease: d.Lease}, true
		}
	}
	return Job{}, false
}

func (d *Delivery) hold() {
	d.Lease = ""
	d.Held = true
	slog.Warn("webhook delivery held", "event_id", d.Event.ID, "attempts", d.Attempts)
}

func (s *State) Finish(job Job, success bool, now time.Time) {
	w := s.Workspaces[job.Event.Workspace]
	if w == nil || job.lease == "" {
		return
	}
	for i := range w.Deliveries {
		d := &w.Deliveries[i]
		if d.Event.ID != job.Event.ID || d.Lease != job.lease {
			continue
		}
		d.Lease = ""
		switch {
		case success:
			d.Acknowledged = now
		case d.Attempts >= d.Event.Rule.MaxAttempts:
			d.hold()
		default:
			d.Next = now.Add(time.Second << min(d.Attempts-1, 10))
		}
		return
	}
}

func (j Job) Send(ctx context.Context) bool {
	return j.send(ctx, nil)
}

func (j Job) send(ctx context.Context, transport http.RoundTripper) bool {
	e := j.Event
	dest, ok := lookup(e.Workspace, e.Rule.Destination)
	if !ok || j.lease == "" {
		return false
	}
	b, err := json.Marshal(e)
	if err != nil {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, dest.URL, bytes.NewReader(b))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(dest.Secret))
	mac.Write(b)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Delino-Gateway-Event-ID", e.ID)
	req.Header.Set("X-Delino-Gateway-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode >= 200 && res.StatusCode < 300
}
