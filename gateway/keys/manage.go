// SPDX-License-Identifier: Apache-2.0

package keys

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"time"
)

func decode(input json.RawMessage, dest any) error {
	if len(input) == 0 {
		input = json.RawMessage("{}")
	}
	if !bytes.HasPrefix(bytes.TrimSpace(input), []byte("{")) {
		return ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(input))
	d.DisallowUnknownFields()
	if d.Decode(dest) != nil || d.Decode(new(any)) != io.EOF {
		return ErrInvalid
	}
	return nil
}

// Execute requires a management identity with permission for the specified
// workspace and action. The caller must authorize an explicit Owner separately.
func (s *State) Execute(actor, workspace, action string, input json.RawMessage, now time.Time) (any, error) {
	if actor == "" || workspace == "" {
		return nil, ErrDenied
	}
	switch action {
	case "key.issue":
		var in struct {
			Name, Owner string
			Policy
		}
		if decode(input, &in) != nil || !in.Policy.valid(now) {
			return nil, ErrInvalid
		}
		if in.Owner == "" {
			in.Owner = actor
		}
		return s.issue(&Key{ID: newID(now), Name: in.Name, Workspace: workspace, Owner: in.Owner, Policy: in.Policy}, now), nil
	case "key.list":
		result := []Key{}
		for _, k := range s.Keys {
			if k.Workspace == workspace {
				result = append(result, *k)
			}
		}
		slices.SortFunc(result, func(a, b Key) int { return cmp.Compare(a.ID, b.ID) })
		return result, nil
	case "key.derive":
		var in struct {
			Name, KeyID, RunID string
			Policy
		}
		if decode(input, &in) != nil || !in.Policy.valid(now) || in.ExpiresAt.IsZero() {
			return nil, ErrInvalid
		}
		a, err := s.Inspect(workspace, in.KeyID, in.RunID, now)
		if err != nil || a.KeyID != in.KeyID {
			return nil, ErrDenied
		}
		parent := s.Keys[in.KeyID]
		if !parent.ExpiresAt.IsZero() && in.ExpiresAt.After(parent.ExpiresAt) {
			return nil, ErrInvalid
		}
		for _, m := range in.Models {
			if !allowed(a.Models, m) {
				return nil, ErrDenied
			}
		}
		for _, p := range in.Providers {
			if !allowed(a.Providers, p) {
				return nil, ErrDenied
			}
		}
		// Delegation cannot expand when a parent later adds grants.
		in.Models = intersect(a.Models, in.Models)
		in.Providers = intersect(a.Providers, in.Providers)
		return s.issue(&Key{ID: newID(now), Name: in.Name, Workspace: workspace, Owner: a.Owner, ParentID: in.KeyID, RunID: in.RunID, Policy: in.Policy}, now), nil
	case "key.update":
		var in struct {
			KeyID                      string
			Models, Providers          []string
			Requests, Tokens, MicroUSD *int64
			ExpiresAt                  *time.Time
		}
		if decode(input, &in) != nil {
			return nil, ErrInvalid
		}
		k, err := s.key(workspace, in.KeyID)
		if err != nil || !k.active(now) || k.ParentID != "" {
			return nil, ErrDenied
		}
		p := k.Policy
		if in.Models != nil {
			p.Models = in.Models
		}
		if in.Providers != nil {
			p.Providers = in.Providers
		}
		if in.ExpiresAt != nil {
			p.ExpiresAt = *in.ExpiresAt
		}
		if in.Requests != nil {
			p.Requests = *in.Requests
		}
		if in.Tokens != nil {
			p.Tokens = *in.Tokens
		}
		if in.MicroUSD != nil {
			p.MicroUSD = *in.MicroUSD
		}
		if !p.valid(now) {
			return nil, ErrInvalid
		}
		k.Policy = p
		return k, nil
	case "key.revoke":
		var in struct{ KeyID, VersionID string }
		if decode(input, &in) != nil {
			return nil, ErrInvalid
		}
		k, err := s.key(workspace, in.KeyID)
		if err != nil {
			return nil, err
		}
		if in.VersionID == "" {
			if k.RevokedAt.IsZero() {
				k.RevokedAt = now
			}
			s.cancelRotation(k, now)
			return k, nil
		}
		for i := range k.Versions {
			v := &k.Versions[i]
			if v.ID == in.VersionID {
				if v.active(now) {
					v.RevokedAt = now
				}
				if !k.active(now) {
					s.cancelRotation(k, now)
				}
				return v, nil
			}
		}
		return nil, ErrDenied
	case "key.rotate", "key.schedule", "key.cancel":
		var in struct {
			KeyID, Destination string
			At                 time.Time
			OverlapSeconds     int64
		}
		if decode(input, &in) != nil || !validOverlap(in.OverlapSeconds) {
			return nil, ErrInvalid
		}
		k, err := s.key(workspace, in.KeyID)
		if err != nil || k.ParentID != "" || !k.active(now) {
			return nil, ErrDenied
		}
		if action == "key.cancel" {
			s.cancelRotation(k, now)
			return k.Rotation, nil
		}
		if plan := k.Rotation; plan != nil && (plan.Status == Scheduled || plan.Status == Delivering) {
			return nil, ErrConflict
		}
		if action == "key.schedule" {
			if strings.TrimSpace(in.Destination) == "" || !in.At.After(now) || (!k.ExpiresAt.IsZero() && !in.At.Before(k.ExpiresAt)) {
				return nil, ErrInvalid
			}
			k.Rotation = &Schedule{ID: newID(now), Destination: in.Destination, At: in.At, OverlapSeconds: in.OverlapSeconds, Status: Scheduled, UpdatedAt: now}
			return k.Rotation, nil
		}
		if !in.At.IsZero() || in.Destination != "" {
			return nil, ErrInvalid
		}
		issued := newVersion(k, now)
		s.activate(k, issued.VersionID, digest(issued.Token), time.Duration(in.OverlapSeconds)*time.Second, now)
		return issued, nil
	case "run.start":
		var in struct {
			KeyID, ParentID, Runtime string
			Caps
		}
		if decode(input, &in) != nil {
			return nil, ErrInvalid
		}
		return s.start(workspace, in.KeyID, in.ParentID, in.Runtime, in.Caps, now)
	case "run.list":
		result := []Run{}
		for _, r := range s.Runs {
			if r.Workspace == workspace {
				result = append(result, *r)
			}
		}
		slices.SortFunc(result, func(a, b Run) int { return cmp.Compare(a.ID, b.ID) })
		return result, nil
	case "run.stop", "run.get", "run.confirm":
		var in struct{ RunID string }
		if decode(input, &in) != nil {
			return nil, ErrInvalid
		}
		if action == "run.stop" {
			return s.Stop(actor, workspace, in.RunID, now)
		}
		if action == "run.get" {
			return s.trace(workspace, in.RunID)
		}
		r := s.Runs[in.RunID]
		if r == nil || r.Workspace != workspace {
			return nil, ErrDenied
		}
		if r.StoppedAt.IsZero() {
			return nil, ErrConflict
		}
		if r.ConfirmedAt.IsZero() {
			r.ConfirmedAt = now
			r.ConfirmedBy = actor
		}
		return r, nil
	case "tool.record":
		var tool Tool
		if decode(input, &tool) != nil {
			return nil, ErrInvalid
		}
		return s.recordTool(workspace, tool, now)
	default:
		return nil, ErrInvalid
	}
}
