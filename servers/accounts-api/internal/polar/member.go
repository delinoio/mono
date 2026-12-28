// SPDX-License-Identifier: FSL-1.1-ALv2

package polar

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/text/unicode/norm"
)

type MemberRole string

const (
	MemberRoleOwner          MemberRole = "owner"
	MemberRoleBillingManager MemberRole = "billing_manager"
	MemberRoleMember         MemberRole = "member"
)

// Member is the part of a Polar team member used for owner reconciliation.
type Member struct {
	ID         string     `json:"id"`
	CustomerID string     `json:"customer_id"`
	Email      string     `json:"email"`
	Role       MemberRole `json:"role"`
}

// HasEmail compares member addresses using Polar's case-insensitive lookup.
// Polar validates and normalizes submitted email addresses before storing
// them, so a confirmed change can return a different spelling.
func (m Member) HasEmail(email string) bool {
	return strings.ToLower(norm.NFC.String(m.Email)) == strings.ToLower(norm.NFC.String(email))
}

func customerMembersPath(customerID string) string {
	return "/v1/customers/" + url.PathEscape(customerID) + "/members"
}

// ListCustomerMembers reads all pages before the caller can remove any
// members. Deleting during pagination would move members into earlier pages.
func (c *Client) ListCustomerMembers(ctx context.Context, customerID string) ([]Member, error) {
	path := customerMembersPath(customerID)
	const pageSize = 100
	var members []Member
	seen := make(map[string]struct{})
	var total, lastPage int
	for page := 1; ; page++ {
		var out struct {
			Items      []Member `json:"items"`
			Pagination struct {
				TotalCount *int `json:"total_count"`
				MaxPage    *int `json:"max_page"`
			} `json:"pagination"`
		}
		if err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s?page=%d&limit=%d", path, page, pageSize), nil, &out); err != nil {
			return nil, err
		}
		if out.Items == nil || out.Pagination.TotalCount == nil || out.Pagination.MaxPage == nil ||
			*out.Pagination.TotalCount < 0 || *out.Pagination.MaxPage < 0 {
			return nil, invalidResponse("polar response is missing member pagination")
		}
		if page == 1 {
			total, lastPage = *out.Pagination.TotalCount, *out.Pagination.MaxPage
		}
		if *out.Pagination.TotalCount != total || *out.Pagination.MaxPage != lastPage ||
			(len(out.Items) == 0 && (total != 0 || lastPage > 1)) {
			return nil, invalidResponse("polar member pagination changed")
		}
		for _, member := range out.Items {
			if _, exists := seen[member.ID]; exists || member.ID == "" || member.CustomerID != customerID {
				return nil, invalidResponse("polar response does not identify distinct customer members")
			}
			switch member.Role {
			case MemberRoleOwner, MemberRoleBillingManager, MemberRoleMember:
			default:
				return nil, invalidResponse("polar response has an unknown member role")
			}
			seen[member.ID] = struct{}{}
			members = append(members, member)
		}
		if page >= lastPage {
			break
		}
	}
	if len(members) != total {
		return nil, invalidResponse("polar response does not account for all customer members")
	}
	return members, nil
}

// DeleteCustomerMember removes one member of a team customer.
func (c *Client) DeleteCustomerMember(ctx context.Context, customerID, memberID string) error {
	return c.send(ctx, c.http, http.MethodDelete, customerMembersPath(customerID)+"/"+url.PathEscape(memberID),
		nil, nil, http.StatusNoContent)
}

// UpdateCustomerOwnerEmail updates the existing owner member's email.
func (c *Client) UpdateCustomerOwnerEmail(ctx context.Context, customerID, memberID, email string) error {
	var member Member
	err := c.do(ctx, http.MethodPatch, customerMembersPath(customerID)+"/"+url.PathEscape(memberID),
		map[string]string{"email": email}, &member)
	if err != nil {
		return err
	}
	if member.ID != memberID || member.CustomerID != customerID || member.Role != MemberRoleOwner || !member.HasEmail(email) {
		return invalidResponse("polar response did not confirm the customer owner email")
	}
	return nil
}
