// SPDX-License-Identifier: FSL-1.1-ALv2

package polartest

import (
	"cmp"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
)

// AddCustomerMember adds a member to an existing customer for a test.
func (s *Server) AddCustomerMember(customerID, email string, role polar.MemberRole) polar.Member {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addCustomerMember(customerID, email, role)
}

func (s *Server) addCustomerMember(customerID, email string, role polar.MemberRole) polar.Member {
	member := polar.Member{ID: s.NewID(), CustomerID: customerID, Email: email, Role: role}
	s.members[customerID][member.ID] = member
	return member
}

// CustomerMembers returns a snapshot of the members of a team customer.
func (s *Server) CustomerMembers(customerID string) []polar.Member {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.customerMembers(customerID)
}

func (s *Server) customerMembers(customerID string) []polar.Member {
	members := slices.Collect(maps.Values(s.members[customerID]))
	slices.SortFunc(members, func(a, b polar.Member) int { return cmp.Compare(a.ID, b.ID) })
	return members
}

func (s *Server) serveCustomerMembers(w http.ResponseWriter, r *http.Request, customerID string, path []string, body map[string]any) {
	members, exists := s.members[customerID]
	if !exists {
		writeNotFound(w)
		return
	}
	if len(path) == 0 && r.Method == http.MethodGet {
		page, pageErr := strconv.Atoi(r.URL.Query().Get("page"))
		limit, limitErr := strconv.Atoi(r.URL.Query().Get("limit"))
		if pageErr != nil || limitErr != nil || page < 1 || limit < 1 || limit > 100 {
			writeFailure(w, http.StatusUnprocessableEntity, CodeValidation)
			return
		}
		all := s.customerMembers(customerID)
		total := len(all)
		maxPage := (total + limit - 1) / limit
		items := []polar.Member{}
		if page <= maxPage {
			start := (page - 1) * limit
			items = all[start:min(start+limit, total)]
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items":      items,
			"pagination": map[string]int{"total_count": total, "max_page": maxPage},
		})
		return
	}
	if len(path) != 1 {
		writeNotFound(w)
		return
	}
	member, exists := members[path[0]]
	if !exists {
		writeNotFound(w)
		return
	}
	switch r.Method {
	case http.MethodDelete:
		if member.Role == polar.MemberRoleOwner {
			writeFailure(w, http.StatusUnprocessableEntity, CodeValidation)
			return
		}
		delete(members, member.ID)
		w.WriteHeader(http.StatusNoContent)
	case http.MethodPatch:
		email, _ := body["email"].(string)
		if email == "" {
			writeFailure(w, http.StatusUnprocessableEntity, CodeValidation)
			return
		}
		for _, other := range members {
			if other.ID != member.ID && strings.EqualFold(other.Email, email) {
				writeFailure(w, http.StatusUnprocessableEntity, CodeValidation)
				return
			}
		}
		member.Email = email
		if at := strings.LastIndexByte(email, '@'); at >= 0 {
			member.Email = email[:at+1] + strings.ToLower(email[at+1:])
		}
		members[member.ID] = member
		writeJSON(w, http.StatusOK, member)
	default:
		writeNotFound(w)
	}
}
