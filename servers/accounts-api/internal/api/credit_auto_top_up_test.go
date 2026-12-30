// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/accounts-api/internal/api"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
	"github.com/delinoio/mono/servers/internal/dbfixture"
)

func TestGetAutoTopUpSettingsWithNoSettingsRow(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	viewer := env.Credit(f.Viewer.ID)
	read := func(wantTotal int64) {
		t.Helper()
		response, err := viewer.GetAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.GetAutoTopUpSettingsRequest{
			BillingAccountId: f.AccountID,
		}))
		if err != nil {
			t.Fatal(err)
		}
		want := &accountsv1.AutoTopUpSettings{MonthToDateUsdMicros: wantTotal}
		if got := response.Msg.GetSettings(); !proto.Equal(got, want) {
			t.Fatalf("settings = %v, want %v", got, want)
		}
	}
	read(0)

	now := env.Clock.Now()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	env.Clock.Advance(monthStart.AddDate(0, 0, 14).Sub(now) - time.Millisecond)
	if _, err := env.DB.Pool.Exec(ctx(), `INSERT INTO top_ups
		(top_up_id, billing_account_id, kind, status, amount_usd_micros, create_time, update_time, cap_time, idempotency_key)
		VALUES
		('01900000-0000-7000-8000-0000000000a1', $1, 'auto', 'completed', $2, $3, $3, $3, NULL),
		('01900000-0000-7000-8000-0000000000a2', $1, 'auto', 'failed', $2, $3, $3, $3, NULL),
		('01900000-0000-7000-8000-0000000000a3', $1, 'manual', 'completed', $2, $3, $3, NULL, '01900000-0000-7000-8000-0000000000b3'),
		('01900000-0000-7000-8000-0000000000a4', $1, 'auto', 'completed', $2, $4, $4, $4, NULL)`,
		f.AccountID, 25*usd, monthStart, monthStart.Add(-time.Microsecond)); err != nil {
		t.Fatal(err)
	}
	read(25 * usd)
}

func TestGetAutoTopUpSettingsReadFailure(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Fixture").GetBillingAccountId()
	if _, err := env.DB.Pool.Exec(ctx(), `ALTER TABLE top_ups RENAME TO top_ups_unavailable`); err != nil {
		t.Fatal(err)
	}
	response, err := env.Credit(owner.ID).GetAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.GetAutoTopUpSettingsRequest{
		BillingAccountId: accountID,
	}))
	wantCode(t, err, connect.CodeInternal)
	if response != nil {
		t.Fatalf("response = %v, want no response on database error", response)
	}
}

// storedAutoTopUp reads the saved automatic top-up columns directly.
func storedAutoTopUp(t *testing.T, env *testenv.Env, accountID string) (enabled bool, threshold, amount, cap int64, found bool) {
	t.Helper()
	rows, err := env.DB.Pool.Query(ctx(), `SELECT auto_top_up_enabled, auto_top_up_threshold_usd_micros,
		auto_top_up_amount_usd_micros, auto_top_up_monthly_cap_usd_micros
		FROM credit_settings WHERE billing_account_id = $1`, accountID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(&enabled, &threshold, &amount, &cap); err != nil {
			t.Fatal(err)
		}
		found = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return enabled, threshold, amount, cap, found
}

func TestUpdateAutoTopUpSettingsUsesMonthAfterAccountLock(t *testing.T) {
	t.Parallel()
	midnight := time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)
	requestTime := midnight.Add(-100 * time.Millisecond)
	for _, tc := range []struct {
		name        string
		releaseTime time.Time
		wantTotal   int64
	}{
		{"next month", midnight.Add(100 * time.Millisecond), 40 * usd},
		{"same month", midnight.Add(-50 * time.Millisecond), 25 * usd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			owner := newPerson(env, "owner")
			accountID := createAccount(t, owner, "Fixture").GetBillingAccountId()
			credit := env.Credit(owner.ID)

			// The January automatic top-up was queued in December. Place
			// failed and manual top-ups in January to check both exclusions.
			if _, err := env.DB.Pool.Exec(ctx(), `INSERT INTO top_ups
				(top_up_id, billing_account_id, kind, status, amount_usd_micros, create_time, update_time, cap_time, idempotency_key)
				VALUES
				('01900000-0000-7000-8000-0000000000a1', $1, 'auto', 'completed', $2, $5, $5, $5, NULL),
				('01900000-0000-7000-8000-0000000000a2', $1, 'auto', 'completed', $3, $5, $6, $6, NULL),
				('01900000-0000-7000-8000-0000000000a3', $1, 'auto', 'failed',    $4, $6, $6, $6, NULL),
				('01900000-0000-7000-8000-0000000000a4', $1, 'manual', 'completed', $4, $6, $6, NULL, '01900000-0000-7000-8000-0000000000b4')`,
				accountID, 25*usd, 40*usd, 50*usd, requestTime, midnight); err != nil {
				t.Fatal(err)
			}

			requested := &accountsv1.AutoTopUpSettings{
				Enabled: true, ThresholdUsdMicros: 10 * usd, AmountUsdMicros: 25 * usd, MonthlyCapUsdMicros: 100 * usd,
			}
			// Clock.Now advances the test clock by one millisecond.
			env.Clock.Advance(requestTime.Sub(env.Clock.Now()) - time.Millisecond)
			var response *connect.Response[accountsv1.UpdateAutoTopUpSettingsResponse]
			err := raceMembershipChange(t, env, accountID, func(pgx.Tx) {
				env.Clock.Advance(tc.releaseTime.Sub(env.Clock.Now()) - time.Millisecond)
			}, func(ctx context.Context) error {
				var err error
				response, err = credit.UpdateAutoTopUpSettings(ctx, connect.NewRequest(&accountsv1.UpdateAutoTopUpSettingsRequest{
					BillingAccountId: accountID,
					Settings:         requested,
				}))
				return err
			})
			wantCode(t, err, 0)

			want := proto.CloneOf(requested)
			want.MonthToDateUsdMicros = tc.wantTotal
			if got := response.Msg.GetSettings(); !proto.Equal(got, want) {
				t.Fatalf("updated settings = %v, want %v", got, want)
			}
			read, err := credit.GetAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.GetAutoTopUpSettingsRequest{
				BillingAccountId: accountID,
			}))
			if err != nil {
				t.Fatal(err)
			}
			if got := read.Msg.GetSettings(); !proto.Equal(got, want) {
				t.Fatalf("saved settings = %v, want %v", got, want)
			}

			var settingsTime, auditTime time.Time
			if err := env.DB.Pool.QueryRow(ctx(), `SELECT s.update_time, a.create_time
				FROM credit_settings s JOIN billing_audit_events a USING (billing_account_id)
				WHERE s.billing_account_id = $1 AND a.kind = $2`,
				accountID, api.AuditAutoTopUpSettingsUpdated).Scan(&settingsTime, &auditTime); err != nil {
				t.Fatal(err)
			}
			// The mutation is stamped after the account lock is acquired, so
			// both rows carry the release time, not the pre-lock request time.
			if !settingsTime.Equal(tc.releaseTime) || !auditTime.Equal(tc.releaseTime) {
				t.Fatalf("settings time = %s, audit time = %s, want lock acquisition time %s for both", settingsTime, auditTime, tc.releaseTime)
			}
		})
	}
}

func TestDisableAutoTopUpWithMissingCapTime(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	owner := env.Credit(f.Owner.ID)
	if _, err := updateAutoTopUp(ctx(), owner, f.AccountID, 100*usd); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Pool.Exec(ctx(), `INSERT INTO top_ups
		(top_up_id, billing_account_id, kind, status, amount_usd_micros, create_time, update_time, cap_time)
		VALUES
		('01900000-0000-7000-8000-0000000000a1', $1, 'auto', 'completed', $2, $3, $3, NULL),
		('01900000-0000-7000-8000-0000000000a2', $1, 'auto', 'completed', $2, $3, $3, $3)`,
		f.AccountID, 25*usd, env.Clock.Now()); err != nil {
		t.Fatal(err)
	}
	before := readBusinessState(t, env, f.AccountID)
	res, err := owner.UpdateAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.UpdateAutoTopUpSettingsRequest{
		BillingAccountId: f.AccountID, Settings: &accountsv1.AutoTopUpSettings{Enabled: false},
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := &accountsv1.AutoTopUpSettings{MonthToDateUsdMicros: 25 * usd}
	if got := res.Msg.GetSettings(); !proto.Equal(got, want) {
		t.Fatalf("disable response = %v, want %v", got, want)
	}
	if _, err := updateAutoTopUp(ctx(), owner, f.AccountID, 100*usd); err == nil {
		t.Fatal("enabled automatic top-ups with an unknown reservation month")
	}
	read, err := owner.GetAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.GetAutoTopUpSettingsRequest{
		BillingAccountId: f.AccountID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := read.Msg.GetSettings(); !proto.Equal(got, want) {
		t.Fatalf("saved settings = %v, want %v", got, want)
	}
	if after := readBusinessState(t, env, f.AccountID); after.AuditEvents != before.AuditEvents+1 {
		t.Fatalf("audit events = %d, want %d", after.AuditEvents, before.AuditEvents+1)
	}
}

// TestUpdateAutoTopUpSettingsReadFailureRollsBack makes the month-to-date
// read in the update transaction fail. The RPC must fail and leave neither
// the settings change nor its audit event behind, because the response is
// read before the commit.
func TestUpdateAutoTopUpSettingsReadFailureRollsBack(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subscribe(t, env, f)
	owner := env.Credit(f.Owner.ID)
	update := func(capUSD int64) (*connect.Response[accountsv1.UpdateAutoTopUpSettingsResponse], error) {
		return owner.UpdateAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.UpdateAutoTopUpSettingsRequest{
			BillingAccountId: f.AccountID,
			Settings: &accountsv1.AutoTopUpSettings{Enabled: true, ThresholdUsdMicros: 10 * usd, AmountUsdMicros: 25 * usd,
				MonthlyCapUsdMicros: capUSD * usd},
		}))
	}
	if _, err := update(100); err != nil {
		t.Fatal(err)
	}
	before := readBusinessState(t, env, f.AccountID)

	// The month-to-date total reads top_ups; without the table the read
	// fails after the settings row was updated in the same transaction.
	if _, err := env.DB.Pool.Exec(ctx(), `ALTER TABLE top_ups RENAME TO top_ups_unavailable`); err != nil {
		t.Fatal(err)
	}
	_, err := update(200)
	wantCode(t, err, connect.CodeInternal)
	if _, err := env.DB.Pool.Exec(ctx(), `ALTER TABLE top_ups_unavailable RENAME TO top_ups`); err != nil {
		t.Fatal(err)
	}

	enabled, threshold, amount, capMicros, found := storedAutoTopUp(t, env, f.AccountID)
	if !found || !enabled || threshold != 10*usd || amount != 25*usd || capMicros != 100*usd {
		t.Fatalf("stored settings after the failed update = %v %d %d %d (found %v), want the previous 100 USD cap", enabled, threshold, amount, capMicros, found)
	}
	if after := readBusinessState(t, env, f.AccountID); after != before {
		t.Fatalf("business state after the failed update = %+v, want %+v", after, before)
	}

	// The same update succeeds once the read works, and records one audit
	// event.
	res, err := update(200)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Msg.GetSettings().GetMonthlyCapUsdMicros(); got != 200*usd {
		t.Fatalf("cap in the response = %d", got)
	}
	if after := readBusinessState(t, env, f.AccountID); after.AuditEvents != before.AuditEvents+1 {
		t.Fatalf("audit events = %d, want %d", after.AuditEvents, before.AuditEvents+1)
	}
}

// autoTopUpWriterTimeout bounds each request of the concurrent update tests.
// A healthy request takes well under a second; a request that stalls, for
// example behind a lock that is never released, reports the timeout instead of
// holding the test until the test binary times out.
const autoTopUpWriterTimeout = 30 * time.Second

// autoTopUpCap is the monthly cap that writer i submits. The caps are
// distinct, so a response shows which writer's settings it holds.
func autoTopUpCap(i int) int64 { return int64(100+i) * usd }

// updateAutoTopUp sends one UpdateAutoTopUpSettings request with the cap and
// returns the response cap.
func updateAutoTopUp(ctx context.Context, owner accountsv1connect.CreditServiceClient, accountID string, capMicros int64) (int64, error) {
	res, err := owner.UpdateAutoTopUpSettings(ctx, connect.NewRequest(&accountsv1.UpdateAutoTopUpSettingsRequest{
		BillingAccountId: accountID,
		Settings: &accountsv1.AutoTopUpSettings{Enabled: true, ThresholdUsdMicros: 10 * usd, AmountUsdMicros: 25 * usd,
			MonthlyCapUsdMicros: capMicros},
	}))
	if err != nil {
		return 0, err
	}
	return res.Msg.GetSettings().GetMonthlyCapUsdMicros(), nil
}

// updateAutoTopUpConcurrently starts one request per writer at once, each with
// its own fixture-owned context that ends after timeout, and returns the
// error of each writer in order. A nil error means that the writer got its
// own cap back. A request that stalls reports a "writer N:" deadline error
// after timeout, and the fixture cancels every request before it returns, so
// no handler or connection outlives the test.
func updateAutoTopUpConcurrently(t *testing.T, owner accountsv1connect.CreditServiceClient, accountID string, writers int, timeout time.Duration) []error {
	t.Helper()
	dones := make([]<-chan error, writers)
	for i := range writers {
		want := autoTopUpCap(i)
		done, stop := startFixtureRPC(t, timeout, func(ctx context.Context) error {
			got, err := updateAutoTopUp(ctx, owner, accountID, want)
			if err != nil {
				return fmt.Errorf("writer %d: %w", i, err)
			}
			if got != want {
				return fmt.Errorf("writer %d: response cap = %d, want its own write %d", i, got, want)
			}
			return nil
		})
		// stop cancels the request and waits for it to return.
		defer stop()
		dones[i] = done
	}
	errs := make([]error, writers)
	for i, done := range dones {
		select {
		case errs[i] = <-done:
		case <-time.After(timeout + fixtureStopTimeout):
			errs[i] = fmt.Errorf("writer %d: no result within %s after its timeout", i, fixtureStopTimeout)
		}
	}
	return errs
}

// TestUpdateAutoTopUpSettingsResponsesMatchOwnWrites runs concurrent updates
// with distinct caps. Each response must hold the settings that its own
// request wrote, not those of a writer that committed after it.
func TestUpdateAutoTopUpSettingsResponsesMatchOwnWrites(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subscribe(t, env, f)
	owner := env.Credit(f.Owner.ID)

	const writers = 12
	submittedCaps := make(map[int64]struct{}, writers)
	for i := range writers {
		submittedCaps[autoTopUpCap(i)] = struct{}{}
	}
	for _, err := range updateAutoTopUpConcurrently(t, owner, f.AccountID, writers, autoTopUpWriterTimeout) {
		if err != nil {
			t.Error(err)
		}
	}

	// Any submitted cap can be the last committed write.
	_, _, _, capMicros, found := storedAutoTopUp(t, env, f.AccountID)
	if !found {
		t.Fatal("auto-top-up settings row is missing after concurrent updates")
	}
	if _, submitted := submittedCaps[capMicros]; !submitted {
		t.Fatalf("stored auto-top-up cap = %d, want a submitted cap", capMicros)
	}

	got, err := owner.GetAutoTopUpSettings(ctx(), connect.NewRequest(&accountsv1.GetAutoTopUpSettingsRequest{BillingAccountId: f.AccountID}))
	if err != nil {
		t.Fatal(err)
	}
	if got.Msg.GetSettings().GetMonthlyCapUsdMicros() != capMicros {
		t.Fatalf("GetAutoTopUpSettings cap = %d, stored %d", got.Msg.GetSettings().GetMonthlyCapUsdMicros(), capMicros)
	}
}

// TestUpdateAutoTopUpSettingsWritersReportTimeout stalls every writer behind
// the billing account lock. Each writer must report its own timeout, and the
// fixture must return and cancel the requests instead of waiting for a lock
// that the test never releases.
func TestUpdateAutoTopUpSettingsWritersReportTimeout(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subscribe(t, env, f)
	owner := env.Credit(f.Owner.ID)

	// The holder uses its own connection and keeps the account lock until
	// the test cleanup rolls it back.
	tx := beginDedicatedHolder(t, env)
	var locked int
	if err := tx.QueryRow(ctx(), `SELECT 1 FROM billing_accounts WHERE billing_account_id = $1 FOR UPDATE`, f.AccountID).Scan(&locked); err != nil {
		t.Fatal(err)
	}

	const writers = 3
	const timeout = 300 * time.Millisecond
	start := time.Now()
	errs := updateAutoTopUpConcurrently(t, owner, f.AccountID, writers, timeout)
	if elapsed := time.Since(start); elapsed > timeout+fixtureStopTimeout {
		t.Fatalf("the fixture returned after %s, want it bound by the %s writer timeout", elapsed, timeout)
	}
	for i, err := range errs {
		if err == nil {
			t.Fatalf("writer %d succeeded while the account lock was held", i)
		}
		if want := fmt.Sprintf("writer %d: ", i); !strings.HasPrefix(err.Error(), want) {
			t.Errorf("writer %d error = %q, want the %q prefix", i, err, want)
		}
		if code := connect.CodeOf(err); code != connect.CodeDeadlineExceeded && code != connect.CodeCanceled {
			t.Errorf("writer %d error code = %v, want deadline_exceeded: %v", i, code, err)
		}
	}
}

// TestUpdateAutoTopUpSettingsResponseIgnoresLaterCommit follows a controlled
// schedule: writer A commits and its COMMIT reply is held back, writer B then
// commits a different cap, and only then does A get its reply. A response that
// the handler builds before the commit holds A's cap. A handler that reads the
// settings again through the pool after the commit returns B's cap instead.
func TestUpdateAutoTopUpSettingsResponseIgnoresLaterCommit(t *testing.T) {
	t.Parallel()
	const marker = "auto-top-up-held-commit"
	capA, capB := autoTopUpCap(0), autoTopUpCap(1)
	fault := dbfixture.NewCommitFault(marker)
	// Writer A holds a pooled connection while writer B runs on another one.
	env := testenv.New(t, testenv.WithCommitFault(fault), testenv.WithMinPoolConns(2*stagedRequestConns))
	f := newFixture(t, env)
	subscribe(t, env, f)
	owner := env.Credit(f.Owner.ID)

	// Only the transaction that writes capA announces itself to the fault. The
	// function sets client_min_messages itself, because the notice would
	// otherwise follow the connection threshold and a fixture URL that starts at
	// warning would hide the marker from the fault wrapper.
	for _, stmt := range []string{
		`CREATE FUNCTION announce_auto_top_up_update() RETURNS trigger LANGUAGE plpgsql SET client_min_messages TO notice AS $$ BEGIN RAISE NOTICE '` + marker + `'; RETURN NEW; END $$`,
		fmt.Sprintf(`CREATE TRIGGER announce_auto_top_up_update AFTER UPDATE ON credit_settings FOR EACH ROW
			WHEN (NEW.auto_top_up_monthly_cap_usd_micros = %d) EXECUTE FUNCTION announce_auto_top_up_update()`, capA),
	} {
		if _, err := env.DB.Pool.Exec(ctx(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	// Release runs before the writers stop, so a failed test never leaves a
	// held reply behind.
	t.Cleanup(fault.Release)

	type result struct {
		cap int64
		err error
	}
	fault.Arm(dbfixture.CommitFaultHoldReply)
	resultA := make(chan result, 1)
	doneA, stopA := startFixtureRPC(t, autoTopUpWriterTimeout, func(ctx context.Context) error {
		got, err := updateAutoTopUp(ctx, owner, f.AccountID, capA)
		resultA <- result{got, err}
		return err
	})
	defer stopA()

	select {
	case <-fault.Held():
	case err := <-doneA:
		t.Fatalf("writer A returned before its COMMIT reply was held: %v", err)
	case <-time.After(lockObservationTimeout):
		t.Fatal("the COMMIT of writer A was not held")
	}
	// A is committed and released the account lock, so B can write now.
	ctxB, cancelB := context.WithTimeout(t.Context(), autoTopUpWriterTimeout)
	defer cancelB()
	gotB, err := updateAutoTopUp(ctxB, owner, f.AccountID, capB)
	if err != nil {
		t.Fatalf("writer B: %v", err)
	}
	if gotB != capB {
		t.Fatalf("writer B response cap = %d, want its own write %d", gotB, capB)
	}

	fault.Release()
	select {
	case got := <-resultA:
		if got.err != nil {
			t.Fatalf("writer A: %v", got.err)
		}
		if got.cap != capA {
			t.Fatalf("writer A response cap = %d, want its own write %d, not the later commit %d", got.cap, capA, capB)
		}
	case <-time.After(lockObservationTimeout):
		t.Fatal("writer A did not return after its COMMIT reply was released")
	}
	if fault.Fired() != 1 {
		t.Fatalf("faults fired = %d, want 1", fault.Fired())
	}
	if _, _, _, stored, _ := storedAutoTopUp(t, env, f.AccountID); stored != capB {
		t.Fatalf("stored auto-top-up cap = %d, want the later commit %d", stored, capB)
	}
}
