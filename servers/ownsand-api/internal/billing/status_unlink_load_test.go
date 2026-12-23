// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
)

// unlinkLoadFailures returns the billing_unlink_retry_load_failed events.
func (f *statusFixture) unlinkLoadFailures(t *testing.T) []map[string]any {
	t.Helper()
	var events []map[string]any
	for line := range strings.Lines(f.logText()) {
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("decode log %q: %v", line, err)
		}
		if event["msg"] == "billing_unlink_retry_load_failed" {
			events = append(events, event)
		}
	}
	return events
}

// renameOwnerUnlinks makes the due-row query fail until the returned function
// restores the table.
func (f *statusFixture) renameOwnerUnlinks(t *testing.T) (restore func()) {
	t.Helper()
	exec := func(query string) {
		t.Helper()
		if _, err := f.db.Pool.Exec(context.Background(), query); err != nil {
			t.Fatal(err)
		}
	}
	exec("ALTER TABLE billing_owner_unlinks RENAME TO billing_owner_unlinks_hidden")
	return func() {
		t.Helper()
		exec("ALTER TABLE billing_owner_unlinks_hidden RENAME TO billing_owner_unlinks")
	}
}

func assertUnlinkLoadFailure(t *testing.T, event map[string]any) {
	t.Helper()
	operation := event["operation"]
	message, _ := event["error"].(string)
	if event["level"] != "WARN" || (operation != "query" && operation != "collect") || !strings.Contains(message, "billing_owner_unlinks") {
		t.Fatalf("billing_unlink_retry_load_failed = %v", event)
	}
}

// TestRetryPendingUnlinksLoadFailure checks that a batch that cannot load its
// due rows logs one warning and leaves them for the next batch, and that a
// canceled context logs nothing.
func TestRetryPendingUnlinksLoadFailure(t *testing.T) {
	t.Parallel()
	f := newStatusFixture(t, time.Date(2026, 11, 8, 9, 0, 0, 0, time.UTC))
	f.addOrg(t, org1)
	f.link(t, org1, accountA)
	f.addPendingUnlink(t, org1)
	f.clock.Advance(time.Second)

	restore := f.renameOwnerUnlinks(t)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.statuses.RetryPendingUnlinks(canceled); err == nil {
		t.Fatal("a canceled batch returned no error")
	}
	if events := f.unlinkLoadFailures(t); len(events) != 0 {
		t.Fatalf("a canceled batch logged %v", events)
	}
	if err := f.statuses.RetryPendingUnlinks(t.Context()); err == nil {
		t.Fatal("a batch without its table returned no error")
	}
	events := f.unlinkLoadFailures(t)
	if len(events) != 1 {
		t.Fatalf("load failure events = %v, want 1", events)
	}
	assertUnlinkLoadFailure(t, events[0])
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 0 {
		t.Fatalf("UnlinkOrganization calls = %d, want 0", n)
	}

	restore()
	if _, _, pending := f.pendingUnlink(t, org1); !pending {
		t.Fatal("the due unlink did not stay")
	}
	if err := f.statuses.RetryPendingUnlinks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, _, pending := f.pendingUnlink(t, org1); pending {
		t.Fatal("the next batch did not process the due unlink")
	}
}

// TestRunUnlinkLoadFailure checks that the status worker reports a failed load
// and that a later tick processes the due row.
func TestRunUnlinkLoadFailure(t *testing.T) {
	t.Parallel()
	f := newStatusFixture(t, time.Date(2026, 11, 8, 10, 0, 0, 0, time.UTC))
	f.addOrg(t, org1)
	f.link(t, org1, accountA)
	f.addPendingUnlink(t, org1)
	f.clock.Advance(time.Second)

	restore := f.renameOwnerUnlinks(t)
	timing := billing.StatusTiming{Poll: time.Hour, Tick: 20 * time.Millisecond, UnlinkBackoffMin: time.Hour, UnlinkBackoffMax: 2 * time.Hour}
	f.runStatuses(t, timing, f.fake.Client(), nil, nil)
	eventually(t, "the load failure warning", func() bool { return len(f.unlinkLoadFailures(t)) > 0 })
	assertUnlinkLoadFailure(t, f.unlinkLoadFailures(t)[0])

	restore()
	eventuallyContext(t, "the retry after the table returned", func(ctx context.Context) bool {
		_, _, pending := f.pendingUnlinkContext(ctx, t, org1)
		return !pending
	})
}
