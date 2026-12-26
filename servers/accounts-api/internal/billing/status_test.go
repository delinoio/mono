// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/accounts-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

// link links an OwnSand organization to the billing account now, as
// LinkOrganization does, and returns the organization ID.
func (f *fixture) link(accountID, name string) string {
	f.t.Helper()
	org, err := uuidv7.NewString()
	if err != nil {
		f.t.Fatal(err)
	}
	linkID, _ := uuidv7.NewString()
	if err := f.s.InObservedTx(ctx(), func(tx pgx.Tx, observations *TxObservations) error {
		if err := LockAccount(ctx(), tx, accountID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx(), `INSERT INTO organization_links (organization_link_id, service, organization_id,
				billing_account_id, organization_name, link_time) VALUES ($1, 'ownsand', $2, $3, $4, $5)`,
			linkID, org, accountID, name, f.s.timestamp()); err != nil {
			return err
		}
		return f.s.SyncStatuses(ctx(), tx, observations, accountID)
	}); err != nil {
		f.t.Fatal(err)
	}
	return org
}

func (f *fixture) status(org string) OrganizationStatus {
	f.t.Helper()
	st, ok, err := CurrentStatus(ctx(), f.db.Pool, "ownsand", org)
	if err != nil || !ok {
		f.t.Fatalf("CurrentStatus(%s) = %v, %v", org, ok, err)
	}
	return st
}

// credit adds credit with a verified one-time charge webhook.
func (f *fixture) credit(accountID string, cents int64) {
	f.t.Helper()
	if code := f.webhook(polar.EventOrderPaid, polartest.Order(polartest.OrderData{
		ID: f.polar.NewID(), BillingReason: polar.BillingReasonPurchase, ProductID: topUpProductID, BillingAccountID: accountID, SubtotalCents: cents,
	})); code != http.StatusOK {
		f.t.Fatalf("credit webhook status %d", code)
	}
}

func (f *fixture) wantStatus(org string, status LinkStatus, reason StatusReason) OrganizationStatus {
	f.t.Helper()
	st := f.status(org)
	if st.Status != status || st.Reason != reason {
		f.t.Fatalf("status of %s = %s/%s, want %s/%s", org, st.Status, st.Reason, status, reason)
	}
	if err := checkStatusTimestamps(st); err != nil {
		f.t.Fatal(err)
	}
	return st
}

// checkStatusTimestamps checks the blocked_since and suspend_time pair of a
// status. An allowed status has neither timestamp. A blocked or suspended
// status has both, and suspend_time is blocked_since plus SuspendAfter. It
// reports an incomplete pair before it compares the interval, so a missing
// timestamp is a diagnostic and never a nil dereference.
func checkStatusTimestamps(st OrganizationStatus) error {
	if st.Status == StatusAllowed {
		if st.BlockedSince != nil || st.SuspendTime != nil {
			return fmt.Errorf("status %s with blocked_since %v and suspend_time %v, want both absent",
				st.Status, st.BlockedSince, st.SuspendTime)
		}
		return nil
	}
	if st.BlockedSince == nil || st.SuspendTime == nil {
		return fmt.Errorf("status %s with blocked_since %v and suspend_time %v, want both present",
			st.Status, st.BlockedSince, st.SuspendTime)
	}
	if !st.SuspendTime.Equal(st.BlockedSince.Add(SuspendAfter)) {
		return fmt.Errorf("suspend_time %v is not blocked_since %v plus 3 days", st.SuspendTime, st.BlockedSince)
	}
	return nil
}

// orgEmails returns the organization status emails as `kind>address`.
func (f *fixture) orgEmails() []string {
	var out []string
	for _, m := range f.email.Messages() {
		if m.Kind == email.KindOrganizationBlocked || m.Kind == email.KindOrganizationSuspended {
			out = append(out, string(m.Kind)+">"+m.To)
		}
	}
	return out
}

func TestStatusStateMachine(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.credit(acct, 1000)
	org := f.link(acct, "Acme <Sandbox>")
	allowed := f.wantStatus(org, StatusAllowed, ReasonNone)
	if allowed.Sequence <= 0 || allowed.LastAllowedSequence != 0 {
		t.Fatalf("initial status = %+v", allowed)
	}

	// Usage that takes the balance to zero blocks the organization at once.
	f.clock.Advance(time.Hour)
	blockedAt := f.s.timestamp()
	f.deduct(acct, 10*usd)
	blocked := f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
	if !blocked.BlockedSince.Equal(blockedAt) || blocked.Sequence <= allowed.Sequence {
		t.Fatalf("blocked = %+v, want blocked_since %v and a higher sequence", blocked, blockedAt)
	}
	// More usage changes nothing: the block continues.
	f.deduct(acct, usd)
	if st := f.status(org); st.Sequence != blocked.Sequence {
		t.Fatalf("sequence changed without a status change: %d -> %d", blocked.Sequence, st.Sequence)
	}

	// The suspension follows exactly 3 days after the block started.
	f.clock.Set(blockedAt.Add(SuspendAfter - time.Microsecond))
	f.s.RunOnce(ctx())
	f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
	f.clock.Set(blockedAt.Add(SuspendAfter))
	f.s.RunOnce(ctx())
	suspended := f.wantStatus(org, StatusSuspended, ReasonNonPositiveBalance)
	if !suspended.BlockedSince.Equal(blockedAt) || !suspended.SuspendTime.Equal(blockedAt.Add(SuspendAfter)) ||
		suspended.Sequence <= blocked.Sequence {
		t.Fatalf("suspended = %+v", suspended)
	}
	f.s.RunOnce(ctx())
	if st := f.status(org); st.Sequence != suspended.Sequence {
		t.Fatalf("a second worker run changed the sequence: %d -> %d", suspended.Sequence, st.Sequence)
	}

	// The owner and the admin got each email once; the viewer got none.
	kinds := strings.Join(f.orgEmails(), " ")
	n := f.lastAccountSeq
	want := fmt.Sprintf("organization_blocked>admin-%d@example.com organization_blocked>owner-%d@example.com "+
		"organization_suspended>admin-%d@example.com organization_suspended>owner-%d@example.com", n, n, n, n)
	if kinds != want {
		t.Fatalf("emails = %s, want %s", kinds, want)
	}
	var msgs []email.Message
	for _, m := range f.email.Messages() {
		if m.Kind == email.KindOrganizationBlocked {
			msgs = append(msgs, m)
		}
	}
	if !strings.Contains(msgs[0].Text, `"Acme <Sandbox>"`) || !strings.Contains(msgs[0].Text, blockedAt.Add(SuspendAfter).Format("January 2, 2006 15:04 UTC")) ||
		!strings.Contains(msgs[0].HTML, "Acme &lt;Sandbox&gt;") {
		t.Fatalf("blocked email does not name the organization and the suspension time:\n%s\n%s", msgs[0].Text, msgs[0].HTML)
	}

	// Credit while the subscription is ACTIVE resumes the organization.
	f.credit(acct, 2500)
	resumed := f.wantStatus(org, StatusAllowed, ReasonNone)
	if resumed.Sequence <= suspended.Sequence {
		t.Fatalf("resumed sequence %d", resumed.Sequence)
	}
	if resumed.LastAllowedSequence != resumed.Sequence {
		t.Fatalf("recovery sequence = %d, want %d", resumed.LastAllowedSequence, resumed.Sequence)
	}
	var since *time.Time
	if err := f.db.Pool.QueryRow(ctx(), `SELECT nonpayment_since FROM billing_accounts WHERE billing_account_id = $1`, acct).Scan(&since); err != nil || since != nil {
		t.Fatalf("nonpayment_since = %v, %v", since, err)
	}
}

func TestStatusSubscriptionAndReasons(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	// Without a subscription the organization is blocked from the link on,
	// with NO_ACTIVE_SUBSCRIPTION, also with a positive balance.
	f.credit(acct, 1000)
	f.clock.Advance(time.Hour)
	linkedAt := f.s.timestamp()
	org := f.link(acct, "")
	st := f.wantStatus(org, StatusBlocked, ReasonNoActiveSubscription)
	if !st.BlockedSince.Equal(linkedAt) {
		t.Fatalf("blocked_since %v, want the link time %v", st.BlockedSince, linkedAt)
	}

	// The subscription payment makes it ALLOWED.
	f.clock.Advance(time.Hour)
	txnID := f.checkout(acct)
	subID := f.polar.NewID()
	f.webhook(polar.EventOrderPaid, polartest.Order(polartest.OrderData{
		ID: txnID, SubscriptionID: subID, BillingReason: polar.BillingReasonSubscriptionCreate, ProductID: subscriptionProductID, SubtotalCents: 1000,
	}))
	recovered := f.wantStatus(org, StatusAllowed, ReasonNone)

	// A canceled subscription blocks it; with a balance of zero as well the
	// reason stays NO_ACTIVE_SUBSCRIPTION.
	f.clock.Advance(time.Hour)
	canceledAt := f.s.timestamp()
	f.webhook("subscription.canceled", map[string]any{"id": subID, "status": "canceled", "modified_at": f.clock.Now()})
	st = f.wantStatus(org, StatusBlocked, ReasonNoActiveSubscription)
	if !st.BlockedSince.Equal(canceledAt) {
		t.Fatalf("blocked_since %v, want %v", st.BlockedSince, canceledAt)
	}
	// The current-status feed replaces the recovery with the later block,
	// but still carries the recovery sequence on the wire.
	page, err := f.s.ListStatusChanges(ctx(), "ownsand", recovered.Sequence-1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 1 || page[0].Sequence != st.Sequence || page[0].Proto().GetLastAllowedSequence() != recovered.Sequence {
		t.Fatalf("status page after missed recovery = %+v, want block %d with recovery %d", page, st.Sequence, recovered.Sequence)
	}
	f.clock.Advance(time.Hour)
	f.deduct(acct, 30*usd)
	after := f.wantStatus(org, StatusBlocked, ReasonNoActiveSubscription)
	if after.Sequence != st.Sequence {
		t.Fatal("the balance changed the status although the subscription reason wins")
	}

	// A second organization linked later is blocked from its own link time,
	// while the first keeps the start of the non-payment.
	f.clock.Advance(24 * time.Hour)
	laterAt := f.s.timestamp()
	org2 := f.link(acct, "Second")
	st2 := f.wantStatus(org2, StatusBlocked, ReasonNoActiveSubscription)
	if !st2.BlockedSince.Equal(laterAt) || !f.status(org).BlockedSince.Equal(canceledAt) {
		t.Fatalf("blocked_since %v and %v", st2.BlockedSince, f.status(org).BlockedSince)
	}
	// Each status has its own sequence.
	if st2.Sequence <= after.Sequence {
		t.Fatalf("sequences %d, %d", after.Sequence, st2.Sequence)
	}
	if st2.LastAllowedSequence != 0 {
		t.Fatalf("new link inherited recovery sequence %d", st2.LastAllowedSequence)
	}

	// An active subscription with a debt keeps the block, now with
	// NON_POSITIVE_BALANCE, and the block start is unchanged.
	f.activate(acct)
	if err := f.s.SyncAccount(ctx(), acct); err != nil {
		t.Fatal(err)
	}
	st = f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
	if !st.BlockedSince.Equal(canceledAt) {
		t.Fatalf("blocked_since %v moved", st.BlockedSince)
	}
}

func TestStatusEmailsAreDeduplicated(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	org := f.link(acct, "Org")
	f.wantStatus(org, StatusBlocked, ReasonNoActiveSubscription)
	for range 3 {
		if err := f.s.SyncAccount(ctx(), acct); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := f.db.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_notifications WHERE billing_account_id = $1
		AND kind = $2`, acct, string(NotifyOrganizationBlocked)).Scan(&n); err != nil || n != 1 {
		t.Fatalf("blocked notifications = %d, %v", n, err)
	}
	if err := f.s.DeliverNotifications(ctx()); err != nil {
		t.Fatal(err)
	}
	for _, m := range f.email.Messages() {
		if m.Kind != email.KindOrganizationBlocked || !strings.Contains(m.Text, "no active subscription") {
			t.Fatalf("unexpected email %s: %s", m.Kind, m.Text)
		}
	}
	// Exactly the owner and the admin each get one blocked notice; the viewer
	// is not an eligible recipient.
	got := f.orgEmails()
	sort.Strings(got)
	kind := string(email.KindOrganizationBlocked)
	want := []string{
		kind + ">" + fmt.Sprintf("admin-%d@example.com", f.lastAccountSeq),
		kind + ">" + fmt.Sprintf("owner-%d@example.com", f.lastAccountSeq),
	}
	if !slices.Equal(got, want) {
		t.Fatalf("blocked notice recipients = %v, want %v", got, want)
	}
	if len(f.email.Messages()) != len(want) {
		t.Fatalf("%d emails, want one to the owner and one to the admin", len(f.email.Messages()))
	}
}

func TestStatusIgnoresUnlinkedOrganizations(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.credit(acct, 1000)
	org := f.link(acct, "")
	if _, err := f.db.Pool.Exec(ctx(), `UPDATE organization_links SET unlink_time = link_time WHERE organization_id = $1`, org); err != nil {
		t.Fatal(err)
	}
	f.deduct(acct, 20*usd)
	if _, ok, err := CurrentStatus(ctx(), f.db.Pool, "ownsand", org); ok || err != nil {
		t.Fatalf("an unlinked organization has a status: %v, %v", ok, err)
	}
	var status string
	if err := f.db.Pool.QueryRow(ctx(), `SELECT billing_status FROM organization_links WHERE organization_id = $1`, org).Scan(&status); err != nil || status != "allowed" {
		t.Fatalf("the unlinked row changed: %s, %v", status, err)
	}
}

// dueLinks links n organizations to n distinct billing accounts without an
// active subscription, so every link is BLOCKED at once, and returns the
// billing accounts and organizations in link order.
func (f *fixture) dueLinks(n int) (accounts, orgs []string) {
	f.t.Helper()
	for i := 0; i < n; i++ {
		acct := f.account()
		accounts = append(accounts, acct)
		orgs = append(orgs, f.link(acct, fmt.Sprintf("Org %d", i)))
	}
	return accounts, orgs
}

func (f *fixture) countStatus(status LinkStatus) int {
	f.t.Helper()
	return f.count(`SELECT count(*) FROM organization_links WHERE unlink_time IS NULL AND billing_status = $1`, string(status))
}

// captureLogs replaces the logger of the service and returns the buffer of
// its JSON records.
func (f *fixture) captureLogs() *bytes.Buffer {
	var buf bytes.Buffer
	f.s.logger = slog.New(slog.NewJSONHandler(&buf, nil))
	return &buf
}

func TestListStatusChangesSuspendsMoreThanOneBatchOfAccounts(t *testing.T) {
	t.Parallel()
	// 101 accounts take two batches, 100 exactly one full batch and a second
	// empty query, and 250 three batches.
	for _, tc := range []struct{ n, batches int }{
		{100, 2},
		{statusRefreshBatchSize + 1, 2},
		{250, 3},
	} {
		n, wantBatches := tc.n, tc.batches
		t.Run(fmt.Sprintf("%d accounts", n), func(t *testing.T) {
			f := newFixture(t)
			_, orgs := f.dueLinks(n)
			if got := f.countStatus(StatusBlocked); got != n {
				t.Fatalf("%d blocked links before the suspension time, want %d", got, n)
			}
			logs := f.captureLogs()
			f.clock.Advance(SuspendAfter)
			statuses, err := f.s.ListStatusChanges(ctx(), "ownsand", 0, 1000)
			if err != nil {
				t.Fatal(err)
			}
			if len(statuses) != n {
				t.Fatalf("ListStatusChanges returned %d statuses, want %d", len(statuses), n)
			}
			for _, st := range statuses {
				if st.Status != StatusSuspended {
					t.Fatalf("%s is %s after its suspension time %v", st.OrganizationID, st.Status, st.SuspendTime)
				}
			}
			if got := f.countStatus(StatusBlocked); got != 0 {
				t.Fatalf("%d links stay blocked", got)
			}
			for _, org := range orgs {
				f.wantStatus(org, StatusSuspended, ReasonNoActiveSubscription)
			}
			events := loggedEvents(t, logs, "billing_suspend_due")
			if len(events) != 1 {
				t.Fatalf("%d billing_suspend_due records, want 1:\n%s", len(events), logs)
			}
			// JSON numbers decode as float64.
			if got, ok := events[0]["accounts"].(float64); !ok || got != float64(n) {
				t.Fatalf("billing_suspend_due records accounts %v, want %d:\n%s", events[0]["accounts"], n, logs)
			}
			if got, ok := events[0]["batches"].(float64); !ok || got != float64(wantBatches) {
				t.Fatalf("billing_suspend_due records batches %v, want %d:\n%s", events[0]["batches"], wantBatches, logs)
			}
			if events[0]["complete"] != true || events[0]["level"] != "INFO" {
				t.Fatalf("billing_suspend_due of a complete sweep records complete %v at level %v:\n%s", events[0]["complete"], events[0]["level"], logs)
			}
		})
	}
}

func TestSuspendDueFiltersStillSelectOnlyMatchingLinks(t *testing.T) {
	t.Parallel()
	const (
		sandRunLinks = 5
		ownsandLinks = statusRefreshBatchSize + 3
	)
	f := newFixture(t)
	accounts, orgs := f.dueLinks(ownsandLinks + sandRunLinks)

	// SuspendDue walks the accounts in ID order, so the five accounts with
	// the highest IDs get the SandRun links. The remaining ownsand links are
	// then more than one batch even after the account filter picked some.
	// The IDs are UUID v7 values, so creation order does not guarantee ID
	// order: sort the pairs explicitly.
	type pair struct{ account, org string }
	pairs := make([]pair, len(accounts))
	for i := range accounts {
		pairs[i] = pair{accounts[i], orgs[i]}
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].account < pairs[j].account })
	ownsand, sandrun := pairs[:ownsandLinks], pairs[ownsandLinks:]
	sandRunOrgs := make([]string, len(sandrun))
	for i, p := range sandrun {
		sandRunOrgs[i] = p.org
	}
	if _, err := f.db.Pool.Exec(ctx(), `UPDATE organization_links SET service = 'sandrun' WHERE organization_id = ANY($1)`, sandRunOrgs); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(SuspendAfter)

	// A billing account filter touches only the listed accounts: the two
	// lowest ownsand accounts and the lowest SandRun account.
	picked := []pair{ownsand[0], ownsand[1], sandrun[0]}
	pickedAccounts := make([]string, len(picked))
	for i, p := range picked {
		pickedAccounts[i] = p.account
	}
	if err := f.s.SuspendDue(ctx(), SuspendFilter{BillingAccountIDs: pickedAccounts}); err != nil {
		t.Fatal(err)
	}
	if got := f.countStatus(StatusSuspended); got != len(picked) {
		t.Fatalf("%d suspended links after the account filter, want %d", got, len(picked))
	}
	// The status helpers read the ownsand service; the SandRun link is checked
	// by the counts below.
	f.wantStatus(ownsand[0].org, StatusSuspended, ReasonNoActiveSubscription)
	f.wantStatus(ownsand[1].org, StatusSuspended, ReasonNoActiveSubscription)
	if got, want := f.count(`SELECT count(*) FROM organization_links WHERE service = 'ownsand' AND billing_status = 'suspended'`), 2; got != want {
		t.Fatalf("%d suspended ownsand links after the account filter, want %d", got, want)
	}
	if got, want := f.count(`SELECT count(*) FROM organization_links WHERE service = 'sandrun' AND billing_status = 'suspended'`), 1; got != want {
		t.Fatalf("%d suspended SandRun links after the account filter, want %d", got, want)
	}
	f.wantStatus(ownsand[2].org, StatusBlocked, ReasonNoActiveSubscription)

	// A service filter suspends the 101 remaining ownsand links, more than
	// one batch of statusRefreshBatchSize accounts, and leaves the other SandRun
	// links blocked.
	logs := f.captureLogs()
	if err := f.s.SuspendDue(ctx(), SuspendFilter{Service: "ownsand"}); err != nil {
		t.Fatal(err)
	}
	if got, want := f.count(`SELECT count(*) FROM organization_links WHERE service = 'ownsand' AND billing_status = 'suspended'`), ownsandLinks; got != want {
		t.Fatalf("%d suspended ownsand links, want %d", got, want)
	}
	if got, want := f.count(`SELECT count(*) FROM organization_links WHERE service = 'ownsand' AND billing_status = 'blocked'`), 0; got != want {
		t.Fatalf("%d blocked ownsand links, want %d", got, want)
	}
	if got, want := f.count(`SELECT count(*) FROM organization_links WHERE service = 'sandrun' AND billing_status = 'suspended'`), 1; got != want {
		t.Fatalf("%d suspended SandRun links, want %d (only the one picked by the account filter)", got, want)
	}
	if got, want := f.count(`SELECT count(*) FROM organization_links WHERE service = 'sandrun' AND billing_status = 'blocked'`), sandRunLinks-1; got != want {
		t.Fatalf("%d blocked SandRun links, want %d", got, want)
	}
	if got := f.countStatus(StatusBlocked); got != sandRunLinks-1 {
		t.Fatalf("%d blocked links, want %d", got, sandRunLinks-1)
	}
	// The 101 accounts take a full batch and a second one with one account.
	for _, want := range []string{`"msg":"billing_suspend_due"`, fmt.Sprintf(`"accounts":%d`, ownsandLinks-2), `"batches":2`} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("log does not contain %s:\n%s", want, logs)
		}
	}
}

// TestSuspendDuePagesByUUIDOrderUnderNumericCollation runs the sweep on a
// database whose default collation sorts digit runs numerically. A text
// ORDER BY then disagrees with the uuid cursor comparison and skips accounts.
// The account IDs are fixed, so the two orders differ at the first page
// boundary in every run.
func TestSuspendDuePagesByUUIDOrderUnderNumericCollation(t *testing.T) {
	t.Parallel()
	const accounts = 2*statusRefreshBatchSize + 50
	f := newFixtureOn(t, dbtest.NewNumericCollation(t))
	// Digit runs sort numerically only under the database collation.
	var numeric bool
	if err := f.db.Pool.QueryRow(ctx(), `SELECT '9'::text < '10'::text`).Scan(&numeric); err != nil {
		t.Fatal(err)
	}
	if !numeric {
		t.Fatal("test database does not sort digit runs numerically")
	}
	// The ordinary IDs end in decimal digits only, so both orders agree on
	// them. boundaryID ends in "99500a...": its leading 9 makes it the highest
	// uuid, but the numeric digit run 99500 puts its text between the 99th
	// (99000) and the 100th (100000) ordinary ID.
	const idPrefix = "01900000-0000-7000-8000-"
	const boundaryID = idPrefix + "99500a000000"
	var ids []string
	for i := 1; i < accounts; i++ {
		ids = append(ids, fmt.Sprintf("%s%012d", idPrefix, 1000*i))
	}
	ids = append(ids, boundaryID)
	var orgs []string
	for i, id := range ids {
		f.accountWithID(id)
		orgs = append(orgs, f.link(id, fmt.Sprintf("Org %d", i)))
	}
	// Check both orders on the stored keys, so that a fixture change cannot
	// let a text ORDER BY return the same pages as the uuid order.
	ordered := func(orderBy string) []string {
		t.Helper()
		rows, err := f.db.Pool.Query(ctx(), `SELECT billing_account_id::text FROM organization_links ORDER BY `+orderBy)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	byUUID := ordered(`organization_links.billing_account_id`)
	byText := ordered(`organization_links.billing_account_id::text`)
	if !slices.Equal(byUUID, ids) {
		t.Fatalf("uuid order of the fixture IDs = %v, want %v", byUUID, ids)
	}
	if got := byText[statusRefreshBatchSize-1]; got != boundaryID {
		t.Fatalf("last ID of the first page in text order = %s, want %s", got, boundaryID)
	}
	f.clock.Advance(SuspendAfter)
	logs := f.captureLogs()
	if err := f.s.SuspendDue(ctx(), SuspendFilter{}); err != nil {
		t.Fatal(err)
	}
	if got := f.countStatus(StatusBlocked); got != 0 {
		t.Fatalf("%d links stay blocked after the sweep", got)
	}
	if got := f.countStatus(StatusSuspended); got != accounts {
		t.Fatalf("%d suspended links, want %d", got, accounts)
	}
	for _, org := range orgs {
		f.wantStatus(org, StatusSuspended, ReasonNoActiveSubscription)
	}
	for _, want := range []string{`"msg":"billing_suspend_due"`, fmt.Sprintf(`"accounts":%d`, accounts), `"batches":3`} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("log does not contain %s:\n%s", want, logs)
		}
	}
}

// TestSuspendDueLogsCommittedProgressWhenALaterAccountFails holds the row lock
// of the second due account, so the sweep suspends the first account in a
// committed transaction and then waits for the lock until the caller cancels.
// The sweep returns the context error unchanged and still logs the committed
// progress, marked as incomplete.
func TestSuspendDueLogsCommittedProgressWhenALaterAccountFails(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	accounts, orgs := f.dueLinks(2)
	// The sweep walks the accounts in ID order, and UUID v7 creation order
	// does not guarantee ID order: sort the pairs.
	type pair struct{ account, org string }
	pairs := []pair{{accounts[0], orgs[0]}, {accounts[1], orgs[1]}}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].account < pairs[j].account })
	first, second := pairs[0], pairs[1]
	f.clock.Advance(SuspendAfter)

	// Another transaction holds the lock that the recomputation of the second
	// account needs.
	holder, err := f.db.Pool.Begin(ctx())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Rollback(ctx()) })
	if _, err := holder.Exec(ctx(), `SELECT 1 FROM billing_accounts WHERE billing_account_id = $1 FOR UPDATE`, second.account); err != nil {
		t.Fatal(err)
	}

	logs := f.captureLogs()
	sweepCtx, cancel := context.WithCancel(ctx())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f.s.SuspendDue(sweepCtx, SuspendFilter{Service: "ownsand"}) }()

	// The first account is committed before the sweep blocks on the second.
	deadline := time.Now().Add(30 * time.Second)
	for f.countStatus(StatusSuspended) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the sweep did not suspend the first account")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	var sweepErr error
	select {
	case sweepErr = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the sweep did not return after the cancellation")
	}
	if !errors.Is(sweepErr, context.Canceled) {
		t.Fatalf("SuspendDue returned %v, want the context error", sweepErr)
	}
	f.wantStatus(first.org, StatusSuspended, ReasonNoActiveSubscription)
	f.wantStatus(second.org, StatusBlocked, ReasonNoActiveSubscription)

	events := loggedEvents(t, logs, "billing_suspend_due")
	if len(events) != 1 {
		t.Fatalf("%d billing_suspend_due records, want 1:\n%s", len(events), logs)
	}
	ev := events[0]
	for key, want := range map[string]any{
		"service":           "ownsand",
		"filtered_accounts": float64(0),
		"accounts":          float64(1),
		"batches":           float64(1),
		"complete":          false,
		"level":             "WARN",
	} {
		if ev[key] != want {
			t.Errorf("billing_suspend_due records %s = %v, want %v:\n%s", key, ev[key], want, logs)
		}
	}
	// The summary carries counts only: no error text and no account ID.
	if summary, err := json.Marshal(ev); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(summary), first.account) || strings.Contains(string(summary), second.account) || strings.Contains(string(summary), "canceled") {
		t.Fatalf("billing_suspend_due carries an account ID or the error text: %s", summary)
	}

	// A complete sweep marks itself complete.
	if err := holder.Rollback(ctx()); err != nil {
		t.Fatal(err)
	}
	logs = f.captureLogs()
	if err := f.s.SuspendDue(ctx(), SuspendFilter{}); err != nil {
		t.Fatal(err)
	}
	events = loggedEvents(t, logs, "billing_suspend_due")
	if len(events) != 1 || events[0]["complete"] != true || events[0]["accounts"] != float64(1) || events[0]["level"] != "INFO" {
		t.Fatalf("billing_suspend_due after the retry = %v, want one complete record of one account", events)
	}
}

// TestSuspendDueFailureWithoutProgressLogsNothing checks that a sweep that
// fails before it recomputed an account returns the error and logs no summary.
func TestSuspendDueFailureWithoutProgressLogsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.dueLinks(2)
	f.clock.Advance(SuspendAfter)
	logs := f.captureLogs()
	canceled, cancel := context.WithCancel(ctx())
	cancel()
	err := f.s.SuspendDue(canceled, SuspendFilter{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("SuspendDue returned %v, want the context error", err)
	}
	if logs.Len() != 0 {
		t.Fatalf("SuspendDue logged without committed progress:\n%s", logs)
	}
	if got := f.countStatus(StatusSuspended); got != 0 {
		t.Fatalf("%d suspended links after the failed sweep, want 0", got)
	}
}

func TestSuspendDueWithoutDueLinksChangesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.dueLinks(3)
	// The links are blocked but not due yet.
	logs := f.captureLogs()
	before := f.count(`SELECT COALESCE(sum(last_sequence), 0)::bigint FROM billing_status_sequences`)
	f.clock.Advance(SuspendAfter - time.Microsecond)
	if err := f.s.SuspendDue(ctx(), SuspendFilter{}); err != nil {
		t.Fatal(err)
	}
	if after := f.count(`SELECT COALESCE(sum(last_sequence), 0)::bigint FROM billing_status_sequences`); after != before {
		t.Fatalf("status sequences changed from %d to %d without a due link", before, after)
	}
	if logs.Len() != 0 {
		t.Fatalf("SuspendDue logged without a due link:\n%s", logs)
	}
	if got := f.countStatus(StatusBlocked); got != 3 {
		t.Fatalf("%d blocked links, want 3", got)
	}
}

// TestStatusIgnoresLowerClockSamples checks that a clock sample below a
// recorded decision never undoes a suspension or a block for unchanged
// billing state, while a real recovery still changes the standing.
func TestStatusIgnoresLowerClockSamples(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.credit(acct, 1000)
	org := f.link(acct, "Acme")
	f.wantStatus(org, StatusAllowed, ReasonNone)

	f.clock.Advance(time.Hour)
	blockedAt := f.s.timestamp()
	f.deduct(acct, 10*usd)
	f.wantStatus(org, StatusBlocked, ReasonNonPositiveBalance)
	f.clock.Set(blockedAt.Add(SuspendAfter))
	f.s.RunOnce(ctx())
	suspended := f.wantStatus(org, StatusSuspended, ReasonNonPositiveBalance)

	// A slower instance or a backward clock step reads a time before the
	// suspension. Neither the status nor the sequence changes.
	for _, back := range []time.Time{blockedAt.Add(SuspendAfter - time.Second), blockedAt.Add(time.Minute), blockedAt.Add(-time.Hour)} {
		f.clock.Set(back)
		if err := f.s.SyncAccount(ctx(), acct); err != nil {
			t.Fatal(err)
		}
		f.s.RunOnce(ctx())
		st := f.wantStatus(org, StatusSuspended, ReasonNonPositiveBalance)
		if st.Sequence != suspended.Sequence || !st.SuspendTime.Equal(*suspended.SuspendTime) {
			t.Fatalf("status at %v = %+v, want unchanged %+v", back, st, suspended)
		}
	}
	if n := len(f.orgEmails()); n != 4 {
		t.Fatalf("emails after lower clock samples = %v", f.orgEmails())
	}

	// A real recovery is time independent and still resumes the link.
	f.credit(acct, 2500)
	resumed := f.wantStatus(org, StatusAllowed, ReasonNone)
	if resumed.Sequence <= suspended.Sequence {
		t.Fatalf("resumed sequence %d, want above %d", resumed.Sequence, suspended.Sequence)
	}
}
