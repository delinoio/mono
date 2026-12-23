// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// fakeDisplayNames is a DisplayNameSource that returns a fixed result and
// records the user IDs of every lookup, so a test can verify the arguments.
type fakeDisplayNames struct {
	names map[string]string
	err   error

	mu    sync.Mutex
	calls [][]string
}

func (f *fakeDisplayNames) DisplayNames(_ context.Context, userIDs []string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, slices.Clone(userIDs))
	return f.names, f.err
}

// recordedCalls returns a copy of the user ID lists of all lookups so far.
func (f *fakeDisplayNames) recordedCalls() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func TestListMembersDisplayNames(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		source      *fakeDisplayNames
		wantNames   map[string]string
		wantWarning bool
	}{
		{
			name: "partial map with an error applies no name",
			source: &fakeDisplayNames{
				names: map[string]string{"alice": "Alice A."},
				err:   errors.New("accounts unavailable"),
			},
			wantWarning: true,
		},
		{
			name: "partial map without an error fills the known names",
			source: &fakeDisplayNames{
				names: map[string]string{"alice": "Alice A."},
			},
			wantNames: map[string]string{"alice": "Alice A."},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t, testenv.WithDisplayNames(tc.source))
			org := env.NewOrg("alice")
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()

			resp, err := env.User(org.Owner).Member.ListMembers(ctx, connect.NewRequest(&sandrunv1.ListMembersRequest{
				OrganizationId: org.ID,
			}))
			if err != nil {
				t.Fatalf("ListMembers must succeed: %v", err)
			}
			members := resp.Msg.GetMembers()
			if len(members) != 3 {
				t.Fatalf("members = %d, want 3", len(members))
			}
			want := tc.wantNames
			ids := make([]string, 0, len(members))
			for _, m := range members {
				ids = append(ids, m.GetUserId())
				if got := m.GetDisplayName(); got != want[m.GetUserId()] {
					t.Errorf("display name of %q = %q, want %q", m.GetUserId(), got, want[m.GetUserId()])
				}
			}
			// The page order is the membership ID order and does not depend on
			// the display names.
			rows, err := env.DB.Pool.Query(ctx, `SELECT user_id FROM memberships WHERE organization_id = $1 ORDER BY membership_id`, org.ID)
			if err != nil {
				t.Fatal(err)
			}
			var wantIDs []string
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					t.Fatal(err)
				}
				wantIDs = append(wantIDs, id)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(ids, wantIDs) {
				t.Errorf("member order = %v, want %v", ids, wantIDs)
			}
			// The lookup must request names for exactly the members of this page.
			calls := tc.source.recordedCalls()
			if len(calls) != 1 {
				t.Fatalf("display name lookups = %d, want 1", len(calls))
			}
			if !slices.Equal(calls[0], ids) {
				t.Errorf("display name lookup IDs = %v, want the page members %v", calls[0], ids)
			}
			warned := strings.Contains(env.Logs.String(), `"msg":"display_names_unavailable"`)
			if warned != tc.wantWarning {
				t.Errorf("display_names_unavailable logged = %t, want %t", warned, tc.wantWarning)
			}
		})
	}
}
