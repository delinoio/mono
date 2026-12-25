// SPDX-License-Identifier: Apache-2.0

package routing

import "time"

// sessionIdle bounds the state that client sessions create. Provider prompt
// caches do not outlive it, so a later request gains nothing from the account.
const sessionIdle = 24 * time.Hour

// affinity ranks a candidate against the route that served the session last.
type affinity int

const (
	noAffinity affinity = iota
	accountAffinity
	routeAffinity
)

func (c Candidate) accountID() string { return id(c.Namespace, c.home(), c.Account) }

func (s *State) session(req Request, now time.Time) preference {
	p := s.Sessions[req.sessionID()]
	if p.At.Before(now.Add(-sessionIdle)) {
		return preference{}
	}
	return p
}

// affinity prefers the exact route. Otherwise it prefers the same account with
// the model of the session, or with the model that a rule selected for this
// request. The providers of an account can know the model of the session under
// different upstream IDs, so the name that a pool resolved identifies it too.
// Another model of the same account does not precede the configured order,
// because the account keeps no cache for it.
func (p preference) affinity(c Candidate, ruleModel string) affinity {
	switch {
	case p.Route == "":
		return noAffinity
	case c.routeID() == p.Route:
		return routeAffinity
	case c.accountID() == p.Account && (c.named(p.Model) || c.named(p.Requested) || c.named(ruleModel)):
		return accountAffinity
	}
	return noAffinity
}

// PruneSessions removes idle affinities. Agents identify each conversation, so
// entries would otherwise accumulate for the whole request retention.
func (s *State) PruneSessions(now time.Time) {
	for k, v := range s.Sessions {
		if v.At.Before(now.Add(-sessionIdle)) {
			delete(s.Sessions, k)
		}
	}
}
