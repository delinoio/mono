// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
)

// ApplyRemoteTx applies one remote status in tx for a test. It returns the
// change and whether a newer status was applied.
func ApplyRemoteTx(ctx context.Context, tx pgx.Tx, r *accountsv1.OrganizationBillingStatus, source string, now time.Time) (Change, bool, error) {
	change, _, err := applyRemoteTx(ctx, tx, r, source, now)
	return change, change.OrganizationID != "", err
}

// TestReportTimer is the idle timer of the reporter as a test controls it.
type TestReportTimer interface {
	C() <-chan time.Time
	Stop() bool
	Reset(d time.Duration) bool
}

// SetReportTimerForTest replaces the factory of the reporter's idle timer.
// Call it before Run; the seam exists only in test builds.
func SetReportTimerForTest(m *Metering, newTimer func(time.Duration) TestReportTimer) {
	m.newTimer = func(d time.Duration) workerTimer { return newTimer(d) }
}

// TestStatusPollTimer is the poll scheduler timer as a test controls it.
type TestStatusPollTimer interface {
	C() <-chan time.Time
	Stop() bool
	Reset(d time.Duration) bool
}

// SetRunSeamsForTest replaces the clock and timer of the poll scheduler.
// Call it before Run.
func SetRunSeamsForTest(s *Statuses, now func() time.Time, newTimer func(time.Duration) TestStatusPollTimer) {
	s.run = runSeams{now: now, newTimer: func(d time.Duration) workerTimer { return newTimer(d) }}
}

// RefreshDirectoryApprovalsForTest runs only the directory refresh for one lease epoch.
func (s *Statuses) RefreshDirectoryApprovalsForTest(ctx context.Context, epoch uint64) error {
	return s.refreshDirectoryApprovals(ctx, epoch)
}
