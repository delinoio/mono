// SPDX-License-Identifier: Apache-2.0

// Package hybrid implements the installation half of the outbound Cloud
// contract. The caller persists State in the same transaction as local policy
// or usage changes. Neither State nor event records contain secret material.
package hybrid

import (
	"crypto/sha256"
	"errors"
	"log/slog"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/google/uuid"
)

var (
	ErrConfig   = errors.New("invalid hybrid settings")
	ErrSync     = errors.New("hybrid synchronization failed")
	ErrRevision = errors.New("invalid hybrid revision")
	ErrDelivery = errors.New("hybrid delivery failed")
	ErrUsage    = errors.New("invalid hybrid usage")
	ErrReplay   = errors.New("hybrid delivery is not held")
)

// State is owned by exactly one installation. Do not expose it directly.
// Persist it even after a rejected revision to retain the failure indicator.
type State struct {
	InstallationID                 string
	Version                        uint64
	Digest                         [32]byte
	LastSync, Expires, LastFailure time.Time
	SyncFailed                     bool
	Windows                        map[int64]Totals
	Outbox                         map[string]Delivery
	LastReport                     time.Time
}

type Revision struct {
	InstallationID string
	Version        uint64
	Configuration  []byte
	Expires        time.Time
}

// Rejection is a fixed diagnostic code that is safe to log.
type Rejection string

const (
	installationMismatch Rejection = "installation_mismatch"
	expiredRevision      Rejection = "expired"
	invalidVersion       Rejection = "version"
	missingConfiguration Rejection = "missing_configuration"
	digestMismatch       Rejection = "digest"
	clockSkew            Rejection = "clock_skew"
	missingInstaller     Rejection = "missing_installer"
)

func (r Revision) rejection(installationID string, now time.Time) Rejection {
	switch {
	case r.InstallationID == "" || (installationID != "" && r.InstallationID != installationID):
		return installationMismatch
	case r.Version == 0:
		return invalidVersion
	case !now.Before(r.Expires):
		return expiredRevision
	case len(r.Configuration) == 0:
		return missingConfiguration
	default:
		return ""
	}
}

func (s *State) Allowed(now time.Time) bool {
	return s.Version != 0 && !now.Before(s.LastSync) && now.Before(s.Expires)
}

func (s *State) Failed(now time.Time) {
	s.LastFailure = now
	s.SyncFailed = true
}

// Apply runs install after checking the revision envelope. The callback must
// validate the document before replacing local policy, with no partial writes
// on error. Renewing a lease cannot change the contents of a version.
func (s *State) Apply(r Revision, now time.Time, install func([]byte) error) error {
	_, err := s.ApplyWithReason(r, now, install)
	return err
}

// ApplyWithReason also returns a safe code for envelope rejection. The
// installer can report its own diagnostic if it refuses the document.
func (s *State) ApplyWithReason(r Revision, now time.Time, install func([]byte) error) (Rejection, error) {
	digest := sha256.Sum256(r.Configuration)
	reason := r.rejection(s.InstallationID, now)
	if reason == "" {
		switch {
		case r.Version < s.Version:
			reason = invalidVersion
		case r.Version == s.Version && s.Digest != digest:
			reason = digestMismatch
		case now.Before(s.LastSync):
			reason = clockSkew
		case install == nil:
			reason = missingInstaller
		}
	}
	if reason != "" {
		s.Failed(now)
		return reason, ErrRevision
	}
	if err := install(r.Configuration); err != nil {
		s.Failed(now)
		return "", ErrRevision
	}
	s.InstallationID = r.InstallationID
	s.Version = r.Version
	s.Digest = digest
	s.LastSync = now
	s.Expires = r.Expires
	s.SyncFailed = false
	return "", nil
}

type Usage struct {
	Input, Output, MicroUSD int64
	Mock                    bool
}

type Totals struct {
	Requests, Input, Output, MicroUSD int64
}

// Record belongs in the local once-only settlement transaction. Count by
// settlement hour, including charged shadow calls and excluding all Mock work.
func (s *State) Record(now time.Time, u Usage) error {
	if u.Mock {
		return nil
	}
	hour := now.UTC().Truncate(time.Hour).Unix()
	total := s.Windows[hour]
	if u.Input < 0 || u.Output < 0 || u.MicroUSD < 0 ||
		total.Requests == math.MaxInt64 || total.Input > math.MaxInt64-u.Input ||
		total.Output > math.MaxInt64-u.Output || total.MicroUSD > math.MaxInt64-u.MicroUSD {
		return ErrUsage
	}
	if s.Windows == nil {
		s.Windows = make(map[int64]Totals)
	}
	total.Requests++
	total.Input += u.Input
	total.Output += u.Output
	total.MicroUSD += u.MicroUSD
	s.Windows[hour] = total
	return nil
}

type Report struct {
	Version             uint64
	LastSync, Expires   time.Time
	Serving, SyncFailed bool
	Held                uint64
}

type Status struct {
	Report
	LastFailure time.Time
	HeldIDs     []string
	Pending     int
	Disclosure  string
}

func (s *State) Status(now time.Time) Status {
	status := Status{
		Report:      Report{Version: s.Version, LastSync: s.LastSync, Expires: s.Expires, Serving: s.Allowed(now), SyncFailed: s.SyncFailed},
		LastFailure: s.LastFailure,
		Disclosure: "Policy changes may be delayed until the next sync. Events identify the installation and event. " +
			"Status reports version, last sync, expiry, serving state, sync failure and held count. " +
			"Usage reports installation totals per UTC settlement hour for requests, input and output tokens and micro-USD. " +
			"Mock traffic is excluded.",
	}
	for id, d := range s.Outbox {
		if d.Held {
			status.HeldIDs = append(status.HeldIDs, id)
		} else {
			status.Pending++
		}
	}
	slices.Sort(status.HeldIDs)
	status.Held = uint64(len(status.HeldIDs))
	return status
}

type Delivery struct {
	ID       string
	Status   *Report
	Webhook  bool
	Hour     int64
	Totals   Totals
	Attempts int
	Next     time.Time
	Held     bool
}

// seal freezes each delta before network I/O. Repeating Flush after a crash
// resends identical data under the original ID. Only one status per destination
// waits for acknowledgement, keeping an outage from queuing unused heartbeats.
func (s *State) seal(now time.Time, webhook bool) {
	if !webhook {
		// Drop deliveries for the disabled destination before counting held items.
		maps.DeleteFunc(s.Outbox, func(_ string, d Delivery) bool { return d.Webhook })
	}
	if s.Outbox == nil {
		s.Outbox = make(map[string]Delivery)
	}
	// Allow for a local clock that leads Cloud by up to its five-minute policy lease.
	const usageSealDelay = 5 * time.Minute
	cutoffHour := now.Add(-usageSealDelay).UTC().Truncate(time.Hour).Unix()
	for hour, total := range s.Windows {
		if hour >= cutoffHour {
			continue
		}
		id := uuid.Must(uuid.NewV7()).String()
		s.Outbox[id] = Delivery{ID: id, Hour: hour, Totals: total}
		delete(s.Windows, hour)
	}
	if now.Before(s.LastReport.Add(time.Minute)) {
		return
	}
	s.LastReport = now
	status := s.Status(now).Report
	pending := map[bool]bool{}
	for _, d := range s.Outbox {
		if d.Status != nil {
			pending[d.Webhook] = true
		}
	}
	for _, hook := range []bool{false, true} {
		if pending[hook] || (hook && !webhook) {
			continue
		}
		id := uuid.Must(uuid.NewV7()).String()
		s.Outbox[id] = Delivery{ID: id, Status: &status, Webhook: hook}
	}
}

// Replay only resets a held delivery. An acknowledgement removes the entry,
// so manual replay cannot create another charge for an acknowledged event.
func (s *State) Replay(id string) error {
	d, ok := s.Outbox[id]
	if !ok || !d.Held {
		return ErrReplay
	}
	d.Held = false
	d.Attempts = 0
	d.Next = time.Time{}
	s.Outbox[id] = d
	return nil
}

func (s *State) hold(d Delivery) {
	d.Held = true
	s.Outbox[d.ID] = d
	slog.Warn("hybrid delivery held", "event_id", d.ID, "attempts", d.Attempts)
}

// claim persists the attempt before sending. A short lease lets another
// replica recover a crashed sender without bypassing the attempt limit.
func (s *State) claim(now time.Time, limit int) (Delivery, bool) {
	var chosen Delivery
	for _, d := range s.Outbox {
		if d.Held || now.Before(d.Next) {
			continue
		}
		if d.Attempts >= limit {
			s.hold(d)
			continue
		}
		if chosen.ID == "" || d.ID < chosen.ID {
			chosen = d
		}
	}
	if chosen.ID == "" {
		return Delivery{}, false
	}
	chosen.Attempts++
	chosen.Next = now.Add(2 * requestTimeout)
	s.Outbox[chosen.ID] = chosen
	return chosen, true
}

func (s *State) finish(d Delivery, ok bool, now time.Time, limit int) {
	if ok {
		delete(s.Outbox, d.ID)
		return
	}
	current, found := s.Outbox[d.ID]
	if !found || current.Held || current.Attempts != d.Attempts || !current.Next.Equal(d.Next) {
		return
	}
	if d.Attempts >= limit {
		s.hold(d)
		return
	}
	d.Next = now.Add(time.Second << min(d.Attempts-1, 10))
	s.Outbox[d.ID] = d
}
