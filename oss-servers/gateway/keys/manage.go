// SPDX-License-Identifier: Apache-2.0

package keys

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

func decode(input json.RawMessage, dest any) error { return schema.Decode(input, dest, ErrInvalid) }

// The following types are the inputs of the key and run actions.
type (
	IssueInput struct {
		Name, Owner string
		Policy
	}
	DeriveInput struct {
		Name, KeyID, RunID string
		Policy
	}
	UpdateInput struct {
		KeyID                      string
		Models, Providers          []string
		Requests, Tokens, MicroUSD *int64
		ExpiresAt                  *time.Time
	}
	RevokeInput struct{ KeyID, VersionID string }
	// RotateInput serves key.rotate, key.schedule and key.cancel.
	RotateInput struct {
		KeyID, Destination string
		At                 time.Time
		OverlapSeconds     int64
	}
	StartInput struct {
		KeyID, ParentID, Runtime string
		Caps
	}
	RunInput struct{ RunID string }
)

// Execute requires a management identity with permission for the specified
// workspace and action. The caller must authorize an explicit Owner separately.
func (s *State) Execute(actor, workspace, action string, input json.RawMessage, now time.Time) (any, error) {
	if actor == "" || workspace == "" {
		return nil, ErrDenied
	}
	switch action {
	case "key.issue":
		var in IssueInput
		if err := decode(input, &in); err != nil {
			return nil, err
		}
		if err := in.Policy.validate(now); err != nil {
			return nil, err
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
		var in DeriveInput
		if err := decode(input, &in); err != nil {
			return nil, err
		}
		if err := in.Policy.validate(now); err != nil {
			return nil, err
		}
		if in.ExpiresAt.IsZero() {
			return nil, schema.New(ErrInvalid, "/ExpiresAt", "A derived key needs an expiry.", "")
		}
		a, err := s.Inspect(workspace, in.KeyID, in.RunID, now)
		if err != nil || a.KeyID != in.KeyID {
			return nil, ErrDenied
		}
		parent := s.Keys[in.KeyID]
		if !parent.ExpiresAt.IsZero() && in.ExpiresAt.After(parent.ExpiresAt) {
			return nil, schema.New(ErrInvalid, "/ExpiresAt", "A derived key must not expire after its parent key.", "")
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
		var in UpdateInput
		if err := decode(input, &in); err != nil {
			return nil, err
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
		if err := p.validate(now); err != nil {
			return nil, err
		}
		k.Policy = p
		return k, nil
	case "key.revoke":
		var in RevokeInput
		if err := decode(input, &in); err != nil {
			return nil, err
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
		var in RotateInput
		if err := decode(input, &in); err != nil {
			return nil, err
		}
		if !validOverlap(in.OverlapSeconds) {
			return nil, schema.New(ErrInvalid, "/OverlapSeconds", "The overlap must be zero or a positive number of seconds.", "")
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
			switch {
			case strings.TrimSpace(in.Destination) == "":
				return nil, schema.New(ErrInvalid, "/Destination", "A scheduled rotation needs a delivery destination.", "")
			case !in.At.After(now):
				return nil, schema.New(ErrInvalid, "/At", "The rotation time must be in the future.", "")
			case !k.ExpiresAt.IsZero() && !in.At.Before(k.ExpiresAt):
				return nil, schema.New(ErrInvalid, "/At", "The rotation time must be before the key expires.", "")
			}
			k.Rotation = &Schedule{ID: newID(now), Destination: in.Destination, At: in.At, OverlapSeconds: in.OverlapSeconds, Status: Scheduled, UpdatedAt: now}
			return k.Rotation, nil
		}
		if !in.At.IsZero() {
			return nil, schema.New(ErrInvalid, "/At", "Only key.schedule accepts a rotation time.", "")
		}
		if in.Destination != "" {
			return nil, schema.New(ErrInvalid, "/Destination", "Only key.schedule accepts a delivery destination.", "")
		}
		issued := newVersion(k, now)
		s.activate(k, issued.VersionID, digest(issued.Token), time.Duration(in.OverlapSeconds)*time.Second, now)
		return issued, nil
	case "run.start":
		var in StartInput
		if err := decode(input, &in); err != nil {
			return nil, err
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
		var in RunInput
		if err := decode(input, &in); err != nil {
			return nil, err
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
		if err := decode(input, &tool); err != nil {
			return nil, err
		}
		return s.recordTool(workspace, tool, now)
	default:
		return nil, ErrInvalid
	}
}
