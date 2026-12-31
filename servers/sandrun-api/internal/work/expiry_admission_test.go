// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
)

// expiryOrganizations returns n organization IDs in a fixed scan order.
func expiryOrganizations(n int) []string {
	orgs := make([]string, n)
	for i := range orgs {
		orgs[i] = fmt.Sprintf("org-%d", i)
	}
	return orgs
}

// listedIDRows returns the listed work IDs.
type listedIDRows struct {
	pgx.Rows

	ids   []string
	index int
}

func (r *listedIDRows) Next() bool {
	r.index++
	return r.index <= len(r.ids)
}

func (r *listedIDRows) Scan(dst ...any) error {
	*dst[0].(*string) = r.ids[r.index-1]
	return nil
}

func (r *listedIDRows) Close()     {}
func (r *listedIDRows) Err() error { return nil }

// TestExpiryRoundsServeEveryOrganization scans nine organizations that all stay
// overdue, in the same order every time, and ends every round before the next
// scan. The ninth gets a round in the second scan, and the organizations then
// take turns.
func TestExpiryRoundsServeEveryOrganization(t *testing.T) {
	t.Parallel()
	orgs := expiryOrganizations(maxExpiryOrganizations + 1)
	e := &Engine{svc: &api.Service{Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	var mu sync.Mutex
	var round []string
	e.queryWorkIDs = func(_ context.Context, query string, args ...any) (pgx.Rows, error) {
		if strings.Contains(query, "DISTINCT organization_id") {
			return &listedIDRows{ids: orgs}, nil
		}
		// The request list of one round: record its organization and leave the
		// round without requests.
		mu.Lock()
		defer mu.Unlock()
		round = append(round, args[0].(string))
		return &listedIDRows{}, nil
	}
	rounds := map[string]int{}
	for scan := range len(orgs) {
		round = nil
		e.expireAll(t.Context())
		if len(round) != maxExpiryOrganizations {
			t.Fatalf("scan %d ran rounds of %v, want %d organizations", scan, round, maxExpiryOrganizations)
		}
		if scan == 1 && !slices.Contains(round, orgs[maxExpiryOrganizations]) {
			t.Fatalf("scan 1 ran rounds of %v, want one for the organization that waited", round)
		}
		for _, org := range round {
			rounds[org]++
		}
	}
	// Each scan leaves out another organization, so over nine scans every one
	// gets the same number of rounds.
	for _, org := range orgs {
		if rounds[org] != maxExpiryOrganizations {
			t.Fatalf("rounds = %v, want %d for every organization", rounds, maxExpiryOrganizations)
		}
	}
}

// TestAdmitExpiryBoundsOrganizations checks that an organization has at most
// one expiry round, that at most maxExpiryOrganizations rounds run at once and
// that a finished round frees its slot.
func TestAdmitExpiryBoundsOrganizations(t *testing.T) {
	t.Parallel()
	e := &Engine{}
	orgs := expiryOrganizations(maxExpiryOrganizations + 1)
	held, extra := orgs[:maxExpiryOrganizations], orgs[maxExpiryOrganizations]
	if got := e.admitExpiry(orgs); !slices.Equal(got, held) {
		t.Fatalf("admitted %v, want %v", got, held)
	}
	if got := e.admitExpiry(orgs); len(got) != 0 {
		t.Fatalf("admitted %v while all slots are taken", got)
	}
	e.endExpiry(held[3])
	if got := e.admitExpiry(orgs); !slices.Equal(got, []string{extra}) {
		t.Fatalf("admitted %v after one round ended, want %s", got, extra)
	}
}

// TestAdmitExpiryRotatesAroundAHeldRound keeps the round of one organization
// running. The others share the remaining slots.
func TestAdmitExpiryRotatesAroundAHeldRound(t *testing.T) {
	t.Parallel()
	e := &Engine{}
	orgs := expiryOrganizations(maxExpiryOrganizations + 2)
	held := orgs[0]
	rounds := map[string]int{}
	for scan := range len(orgs) - 1 {
		for _, org := range e.admitExpiry(orgs) {
			rounds[org]++
			if len(e.expiring) > maxExpiryOrganizations {
				t.Fatalf("scan %d runs %d rounds", scan, len(e.expiring))
			}
			if org != held {
				e.endExpiry(org)
			}
		}
	}
	// The first scan gives the held organization one of the eight slots.
	if rounds[held] != 1 {
		t.Fatalf("rounds = %v, want one for %s", rounds, held)
	}
	for _, org := range orgs[1:] {
		if rounds[org] < maxExpiryOrganizations-2 {
			t.Fatalf("rounds = %v, want the organizations to share the slots", rounds)
		}
	}
}

// TestAdmitExpiryKeepsThePlaceOfAWaitingOrganization drops some organizations
// from every other scan. They join the line again at its end, so they cannot
// pass an organization that stays overdue.
func TestAdmitExpiryKeepsThePlaceOfAWaitingOrganization(t *testing.T) {
	t.Parallel()
	e := &Engine{}
	orgs := expiryOrganizations(2*maxExpiryOrganizations + 1)
	steady := orgs[2*maxExpiryOrganizations]
	groups := [][]string{orgs[:maxExpiryOrganizations], orgs[maxExpiryOrganizations : 2*maxExpiryOrganizations]}
	for scan := range 2 {
		eligible := append(slices.Clone(groups[scan]), steady)
		admitted := e.admitExpiry(eligible)
		if got, want := slices.Contains(admitted, steady), scan == 1; got != want {
			t.Fatalf("scan %d admitted %v, round for %s = %t, want %t", scan, admitted, steady, got, want)
		}
		for _, org := range admitted {
			e.endExpiry(org)
		}
	}
}

// TestAdmitExpiryForgetsOrganizationsWithoutOverdueRequests checks that the
// line holds only organizations of the latest scan, the next in turn first.
func TestAdmitExpiryForgetsOrganizationsWithoutOverdueRequests(t *testing.T) {
	t.Parallel()
	e := &Engine{}
	orgs := expiryOrganizations(maxExpiryOrganizations + 2)
	e.admitExpiry(orgs)
	want := append(slices.Clone(orgs[maxExpiryOrganizations:]), orgs[:maxExpiryOrganizations]...)
	if !slices.Equal(e.expiryLine, want) {
		t.Fatalf("line = %v, want %v", e.expiryLine, want)
	}
	last := orgs[maxExpiryOrganizations+1:]
	e.admitExpiry(last)
	if !slices.Equal(e.expiryLine, last) {
		t.Fatalf("line = %v, want %v", e.expiryLine, last)
	}
	e.admitExpiry(nil)
	if len(e.expiryLine) != 0 {
		t.Fatalf("line = %v after a scan without overdue requests", e.expiryLine)
	}
}

// expireAll runs one expiry round, as Run does for each tick, and returns when
// that round ended.
func (e *Engine) expireAll(ctx context.Context) {
	var wg sync.WaitGroup
	e.startExpiry(ctx, &wg)
	wg.Wait()
}
