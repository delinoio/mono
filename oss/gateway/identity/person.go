// SPDX-License-Identifier: Apache-2.0

package identity

import "time"

// Person returns the person for whom an actor works. A service account works
// for the person who created it. The result is empty for an unknown actor and
// for a service account whose creator does not exist.
func (s *State) Person(actor string) string {
	if svc, ok := s.Services[actor]; ok {
		actor = svc.Owner
	}
	if actor == "" || s.Accounts[actor].ID == "" {
		return ""
	}
	return actor
}

// RecoveredSince reports whether somebody reset the password of a person with a
// recovery ticket after the given time. The installation owner issues that
// ticket, so the person who signs in afterwards can be a different one.
func (s *State) RecoveredSince(person string, at time.Time) bool {
	recovered := s.Accounts[person].Recovered
	return !recovered.IsZero() && !recovered.Before(at)
}
