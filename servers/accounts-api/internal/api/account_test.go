// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

func assertCode(t *testing.T, err error, want connect.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("got nil error, want %v", want)
	}
	if got := connect.CodeOf(err); got != want {
		t.Fatalf("got code %v (%v), want %v", got, err, want)
	}
}

func TestAccountProfileLifecycle(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()

	createdAt := time.Date(2025, 3, 12, 9, 0, 0, 0, time.UTC)
	env.Directory.Set("usr_alex", directory.User{
		PrimaryEmail:  "alex@delino.io",
		EmailVerified: true,
		Name:          "Alex From Logto",
		Username:      "alexlogto",
		Avatar:        "https://cdn.example.test/alex.png",
		CreatedAt:     createdAt,
	})
	env.Directory.Set("usr_bob", directory.User{
		PrimaryEmail:  "bob@delino.io",
		EmailVerified: true,
		Name:          "Bob",
	})

	alex := env.AccountClient(env.Issuer.UserToken(t, "usr_alex"))
	bob := env.AccountClient(env.Issuer.UserToken(t, "usr_bob"))

	// First read hydrates defaults from Logto directory and reserves the
	// directory username in account_profiles so another user cannot claim it.
	got, err := alex.GetProfile(ctx, connect.NewRequest(&accountsv1.GetProfileRequest{}))
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	if got.Msg.Profile.UserId != "usr_alex" ||
		got.Msg.Profile.DisplayName != "Alex From Logto" ||
		got.Msg.Profile.Username != "alexlogto" ||
		got.Msg.Profile.PrimaryEmail != "alex@delino.io" ||
		!got.Msg.Profile.EmailVerified {
		t.Fatalf("unexpected initial profile: %+v", got.Msg.Profile)
	}

	// Another user cannot steal Alex's hydrated username.
	_, err = bob.UpdateProfile(ctx, connect.NewRequest(&accountsv1.UpdateProfileRequest{
		DisplayName: "Bob",
		Username:    "alexlogto",
	}))
	assertCode(t, err, connect.CodeAlreadyExists)

	// Alex can save their own hydrated username without conflict.
	if _, err := alex.UpdateProfile(ctx, connect.NewRequest(&accountsv1.UpdateProfileRequest{
		DisplayName: "Alex From Logto",
		Username:    "alexlogto",
	})); err != nil {
		t.Fatalf("UpdateProfile keeping hydrated username: %v", err)
	}

	// If another user already claimed a handle before a directory user first
	// calls GetProfile, hydration reconciles the conflict by clearing the
	// duplicate handle rather than exposing the same handle to both users.
	if _, err := bob.UpdateProfile(ctx, connect.NewRequest(&accountsv1.UpdateProfileRequest{
		DisplayName: "Bob",
		Username:    "charlielogto",
	})); err != nil {
		t.Fatalf("Bob UpdateProfile claiming charlielogto: %v", err)
	}
	env.Directory.Set("usr_charlie", directory.User{
		PrimaryEmail:  "charlie@delino.io",
		EmailVerified: true,
		Name:          "  Charlie  ",
		Username:      "charlielogto",
		Avatar:        "http://cdn.example.test/charlie.png",
	})
	charlie := env.AccountClient(env.Issuer.UserToken(t, "usr_charlie"))
	charlieGot, err := charlie.GetProfile(ctx, connect.NewRequest(&accountsv1.GetProfileRequest{}))
	if err != nil {
		t.Fatalf("Charlie GetProfile: %v", err)
	}
	if charlieGot.Msg.Profile.Username != "" {
		t.Fatalf("expected conflicting hydrated username to be cleared, got %q", charlieGot.Msg.Profile.Username)
	}
	if charlieGot.Msg.Profile.DisplayName != "Charlie" || charlieGot.Msg.Profile.AvatarUrl != "" {
		t.Fatalf("unexpected hydrated profile after username conflict: %+v", charlieGot.Msg.Profile)
	}
	if _, err := charlie.UpdateProfile(ctx, connect.NewRequest(&accountsv1.UpdateProfileRequest{
		DisplayName: "Charlie Updated",
		Username:    charlieGot.Msg.Profile.Username,
	})); err != nil {
		t.Fatalf("Charlie UpdateProfile saving reconciled profile: %v", err)
	}

	// Update profile with a valid PNG data URI avatar.
	pngURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("fakepng"))
	updated, err := alex.UpdateProfile(ctx, connect.NewRequest(&accountsv1.UpdateProfileRequest{
		DisplayName: "  Alex Kim  ",
		Username:    "alexkim",
		AvatarUrl:   pngURI,
	}))
	if err != nil {
		t.Fatalf("UpdateProfile: %v", err)
	}
	if updated.Msg.Profile.DisplayName != "Alex Kim" ||
		updated.Msg.Profile.Username != "alexkim" ||
		updated.Msg.Profile.AvatarUrl != pngURI {
		t.Fatalf("unexpected updated profile: %+v", updated.Msg.Profile)
	}

	// Duplicate username is rejected with already_exists.
	_, err = bob.UpdateProfile(ctx, connect.NewRequest(&accountsv1.UpdateProfileRequest{
		DisplayName: "Bob",
		Username:    "alexkim",
	}))
	assertCode(t, err, connect.CodeAlreadyExists)

	// Invalid profile fields fail with invalid_argument.
	for _, tc := range []struct {
		name string
		req  *accountsv1.UpdateProfileRequest
	}{
		{"blank display name", &accountsv1.UpdateProfileRequest{DisplayName: "   "}},
		{"short username", &accountsv1.UpdateProfileRequest{DisplayName: "Alex", Username: "ab"}},
		{"uppercase username", &accountsv1.UpdateProfileRequest{DisplayName: "Alex", Username: "AlexKim"}},
		{"http avatar url", &accountsv1.UpdateProfileRequest{DisplayName: "Alex", AvatarUrl: "http://example.test/a.png"}},
		{"svg data uri", &accountsv1.UpdateProfileRequest{DisplayName: "Alex", AvatarUrl: "data:image/svg+xml;base64,PHN2Zz4="}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := alex.UpdateProfile(ctx, connect.NewRequest(tc.req))
			assertCode(t, err, connect.CodeInvalidArgument)
		})
	}
}

func TestAccountProfileHydratesValidatedDirectoryFields(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()

	for _, tc := range []struct {
		name            string
		userID          string
		directoryName   string
		directoryAvatar string
		wantName        string
		wantAvatar      string
	}{
		{
			name:            "overlong name and HTTP avatar",
			userID:          "usr_overlong",
			directoryName:   strings.Repeat("界", 101),
			directoryAvatar: "http://cdn.example.test/avatar.png",
		},
		{
			name:            "control character and unsupported data URI",
			userID:          "usr_control",
			directoryName:   "Alex\nKim",
			directoryAvatar: "data:image/svg+xml;base64,PHN2Zz4=",
		},
		{
			name:            "valid trimmed name and HTTPS avatar",
			userID:          "usr_valid",
			directoryName:   "  Alex Kim  ",
			directoryAvatar: "  https://cdn.example.test/avatar.png  ",
			wantName:        "Alex Kim",
			wantAvatar:      "https://cdn.example.test/avatar.png",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env.Directory.Set(tc.userID, directory.User{Name: tc.directoryName, Avatar: tc.directoryAvatar})
			client := env.AccountClient(env.Issuer.UserToken(t, tc.userID))
			got, err := client.GetProfile(ctx, connect.NewRequest(&accountsv1.GetProfileRequest{}))
			if err != nil {
				t.Fatalf("GetProfile: %v", err)
			}
			profile := got.Msg.Profile
			if profile.DisplayName != tc.wantName || profile.AvatarUrl != tc.wantAvatar {
				t.Errorf("GetProfile returned name %q and avatar %q, want %q and %q", profile.DisplayName, profile.AvatarUrl, tc.wantName, tc.wantAvatar)
			}
			var storedName, storedAvatar string
			if err := env.DB.Pool.QueryRow(ctx, `SELECT display_name, avatar_url FROM account_profiles WHERE user_id = $1`, tc.userID).
				Scan(&storedName, &storedAvatar); err != nil {
				t.Fatalf("read stored profile: %v", err)
			}
			if storedName != tc.wantName || storedAvatar != tc.wantAvatar {
				t.Errorf("stored name %q and avatar %q, want %q and %q", storedName, storedAvatar, tc.wantName, tc.wantAvatar)
			}
			updated, err := client.UpdateProfile(ctx, connect.NewRequest(&accountsv1.UpdateProfileRequest{
				DisplayName: "New Name",
				AvatarUrl:   profile.AvatarUrl,
			}))
			if err != nil {
				t.Fatalf("UpdateProfile reusing hydrated avatar: %v", err)
			}
			if updated.Msg.Profile.DisplayName != "New Name" || updated.Msg.Profile.AvatarUrl != tc.wantAvatar {
				t.Fatalf("unexpected updated profile: %+v", updated.Msg.Profile)
			}
		})
	}
}

func TestAccountPreferencesLifecycle(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()

	alex := env.AccountClient(env.Issuer.UserToken(t, "usr_alex"))

	// Defaults when never saved.
	got, err := alex.GetPreferences(ctx, connect.NewRequest(&accountsv1.GetPreferencesRequest{}))
	if err != nil {
		t.Fatalf("GetPreferences: %v", err)
	}
	if got.Msg.Preferences.Appearance != accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_SYSTEM ||
		!got.Msg.Preferences.BillingAndAccountNoticesEnabled ||
		got.Msg.Preferences.ProductUpdatesEnabled {
		t.Fatalf("unexpected default preferences: %+v", got.Msg.Preferences)
	}

	// Save custom preferences.
	saved, err := alex.UpdatePreferences(ctx, connect.NewRequest(&accountsv1.UpdatePreferencesRequest{
		Language:                        "ko",
		TimeZone:                        "Asia/Seoul",
		Appearance:                      accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_DARK,
		BillingAndAccountNoticesEnabled: false,
		ProductUpdatesEnabled:           true,
	}))
	if err != nil {
		t.Fatalf("UpdatePreferences: %v", err)
	}
	if saved.Msg.Preferences.Language != "ko" ||
		saved.Msg.Preferences.TimeZone != "Asia/Seoul" ||
		saved.Msg.Preferences.Appearance != accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_DARK ||
		saved.Msg.Preferences.BillingAndAccountNoticesEnabled ||
		!saved.Msg.Preferences.ProductUpdatesEnabled {
		t.Fatalf("unexpected saved preferences: %+v", saved.Msg.Preferences)
	}

	// Validation errors.
	for _, tc := range []struct {
		name string
		req  *accountsv1.UpdatePreferencesRequest
	}{
		{"unsupported language", &accountsv1.UpdatePreferencesRequest{Language: "xx", Appearance: accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_SYSTEM}},
		{"invalid time zone", &accountsv1.UpdatePreferencesRequest{TimeZone: "Mars/Olympus", Appearance: accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_SYSTEM}},
		{"local time zone", &accountsv1.UpdatePreferencesRequest{TimeZone: "Local", Appearance: accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_SYSTEM}},
		{"unspecified appearance", &accountsv1.UpdatePreferencesRequest{Appearance: accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_UNSPECIFIED}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := alex.UpdatePreferences(ctx, connect.NewRequest(tc.req))
			assertCode(t, err, connect.CodeInvalidArgument)
		})
	}
}

func TestAccountPreferencesSuppressBillingNotifications(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()

	f := newFixture(t, env)
	adminAccount := env.AccountClient(env.Issuer.UserToken(t, f.Admin.ID))

	// Admin opts out of billing and account notices.
	if _, err := adminAccount.UpdatePreferences(ctx, connect.NewRequest(&accountsv1.UpdatePreferencesRequest{
		Appearance:                      accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_SYSTEM,
		BillingAndAccountNoticesEnabled: false,
	})); err != nil {
		t.Fatalf("UpdatePreferences: %v", err)
	}

	// Trigger a low-balance billing notification by activating a subscription
	// and expiring its credit grant.
	subscribe(t, env, f)
	now := env.Clock.Now()
	env.Clock.Advance(time.Date(now.Year()+2, 1, 1, 0, 0, 0, 0, time.UTC).Sub(now))
	if err := env.Billing.ExpireGrants(ctx); err != nil {
		t.Fatalf("ExpireGrants: %v", err)
	}
	if err := env.Billing.DeliverNotifications(ctx); err != nil {
		t.Fatalf("DeliverNotifications: %v", err)
	}

	var ownerCount, adminCount int
	for _, msg := range env.Email.Messages() {
		if msg.Kind != email.KindLowBalance {
			continue
		}
		switch msg.To {
		case f.Owner.Email:
			ownerCount++
		case f.Admin.Email:
			adminCount++
		}
	}
	if ownerCount != 1 || adminCount != 0 {
		t.Fatalf("low_balance emails: owner=%d admin=%d, want owner=1 admin=0", ownerCount, adminCount)
	}

	// Also verify concurrent opt-out between initial recipient selection and
	// per-recipient eligibility check skips delivery.
	if _, err := adminAccount.UpdatePreferences(ctx, connect.NewRequest(&accountsv1.UpdatePreferencesRequest{
		Appearance:                      accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_SYSTEM,
		BillingAndAccountNoticesEnabled: true,
	})); err != nil {
		t.Fatalf("re-enable preferences: %v", err)
	}
	if _, err := env.DB.Pool.Exec(ctx, `INSERT INTO billing_notifications
		(notification_id, billing_account_id, kind, dedup_key, details, create_time, next_attempt_time)
		VALUES ('01960000-0000-7000-8000-000000000001', $1, 'low_balance', 'test/concurrent-opt-out', '{"balance":"0","threshold":"10000000"}', $2, $2)`,
		f.AccountID, env.Clock.Now()); err != nil {
		t.Fatalf("insert second notification: %v", err)
	}
	optedOut := false
	env.Directory.SetOnUser(func() {
		if optedOut {
			return
		}
		optedOut = true
		_, _ = adminAccount.UpdatePreferences(ctx, connect.NewRequest(&accountsv1.UpdatePreferencesRequest{
			Appearance:                      accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_SYSTEM,
			BillingAndAccountNoticesEnabled: false,
		}))
	})
	defer env.Directory.SetOnUser(nil)
	if err := env.Billing.DeliverNotifications(ctx); err != nil {
		t.Fatalf("DeliverNotifications second pass: %v", err)
	}
	adminCount = 0
	for _, msg := range env.Email.Messages() {
		if msg.Kind == email.KindLowBalance && msg.To == f.Admin.Email {
			adminCount++
		}
	}
	if adminCount != 0 {
		t.Fatalf("expected concurrent opt-out to suppress admin email, got %d", adminCount)
	}
}

func TestAccountDataExportAndRateLimit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()

	billingClient := env.User("usr_alex", "alex@delino.io", "Alex Kim")
	accountClient := env.AccountClient(env.Issuer.UserToken(t, "usr_alex"))

	created, err := billingClient.CreateBillingAccount(ctx, connect.NewRequest(&accountsv1.CreateBillingAccountRequest{
		Name: "Acme Robotics",
	}))
	if err != nil {
		t.Fatalf("CreateBillingAccount: %v", err)
	}

	resp, err := accountClient.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
	if err != nil {
		t.Fatalf("RequestDataExport: %v", err)
	}
	if resp.Msg.Export.ExportId == "" || resp.Msg.Export.Status != accountsv1.AccountDataExportStatus_ACCOUNT_DATA_EXPORT_STATUS_COMPLETED {
		t.Fatalf("unexpected export response: %+v", resp.Msg.Export)
	}

	msgs := env.Email.Messages()
	if len(msgs) != 1 || msgs[0].Kind != email.KindAccountDataExport || msgs[0].To != "alex@delino.io" {
		t.Fatalf("unexpected export emails: %+v", msgs)
	}
	if !strings.Contains(msgs[0].Text, created.Msg.BillingAccount.BillingAccountId) || !strings.Contains(msgs[0].Text, "Acme Robotics") {
		t.Fatalf("export email text missing billing account: %s", msgs[0].Text)
	}

	// Verify the JSON block in the email body parses cleanly.
	idx := strings.Index(msgs[0].Text, "{")
	end := strings.LastIndex(msgs[0].Text, "}")
	if idx < 0 || end <= idx {
		t.Fatalf("missing json in export email")
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(msgs[0].Text[idx:end+1]), &parsed); err != nil {
		t.Fatalf("invalid export json: %v", err)
	}

	// Exceeding 3 requests in 24h fails with resource_exhausted.
	for i := 0; i < 2; i++ {
		if _, err := accountClient.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{})); err != nil {
			t.Fatalf("RequestDataExport #%d: %v", i+2, err)
		}
	}
	_, err = accountClient.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
	assertCode(t, err, connect.CodeResourceExhausted)
}

func TestAccountDataExportPreservesIdentityAcrossUncertainOutcome(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()

	_ = env.User("usr_alex", "alex@delino.io", "Alex Kim")
	accountClient := env.AccountClient(env.Issuer.UserToken(t, "usr_alex"))

	// A confirmed rejection on a new export marks it failed and does not leave
	// a pending row or consume the daily limit.
	env.Email.SetErr(errors.New("provider rejected"))
	_, err := accountClient.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
	assertCode(t, err, connect.CodeUnavailable)

	var failedCount, pendingCount int
	if err := env.DB.Pool.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE status = 'failed'),
		count(*) FILTER (WHERE status = 'pending')
		FROM account_data_exports WHERE user_id = 'usr_alex'`).Scan(&failedCount, &pendingCount); err != nil {
		t.Fatalf("query export counts after rejection: %v", err)
	}
	if failedCount != 1 || pendingCount != 0 {
		t.Fatalf("after confirmed rejection: failed=%d pending=%d, want 1 and 0", failedCount, pendingCount)
	}

	// An uncertain provider acknowledgement (ErrAcceptanceUnknown) preserves
	// the persisted pending export ID and reuses the exact same idempotency key
	// on retry instead of creating a new export.
	env.Email.SetErr(email.ErrAcceptanceUnknown)
	_, err = accountClient.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
	assertCode(t, err, connect.CodeUnavailable)

	var pendingID string
	if err := env.DB.Pool.QueryRow(ctx, `SELECT export_id::text FROM account_data_exports
		WHERE user_id = 'usr_alex' AND status = 'pending'`).Scan(&pendingID); err != nil {
		t.Fatalf("expected persisted pending export after ErrAcceptanceUnknown: %v", err)
	}

	// GetAccountDeletionStatus only reports completed exports.
	status, err := accountClient.GetAccountDeletionStatus(ctx, connect.NewRequest(&accountsv1.GetAccountDeletionStatusRequest{}))
	if err != nil {
		t.Fatalf("GetAccountDeletionStatus: %v", err)
	}
	if status.Msg.LatestExport != nil {
		t.Fatalf("expected no completed export yet, got %+v", status.Msg.LatestExport)
	}

	// Retry after provider recovers reuses the persisted export ID and
	// idempotency key and marks the export completed.
	env.Email.SetErr(nil)
	resp, err := accountClient.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
	if err != nil {
		t.Fatalf("retry RequestDataExport: %v", err)
	}
	if resp.Msg.Export.ExportId != pendingID {
		t.Fatalf("retry export_id = %q, want reused %q", resp.Msg.Export.ExportId, pendingID)
	}
	msgs := env.Email.Messages()
	if len(msgs) != 1 || msgs[0].IdempotencyKey != "account-data-export/"+pendingID {
		t.Fatalf("expected 1 export message with reused key %q, got %+v", "account-data-export/"+pendingID, msgs)
	}

	// That completed export plus 2 more reach the 3/day limit, and the earlier
	// confirmed rejection does not consume a slot.
	for i := 0; i < 2; i++ {
		if _, err := accountClient.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{})); err != nil {
			t.Fatalf("RequestDataExport #%d: %v", i+2, err)
		}
	}
	_, err = accountClient.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
	assertCode(t, err, connect.CodeResourceExhausted)
}

func TestAccountDataExportRetryChecksPrimaryEmail(t *testing.T) {
	t.Parallel()
	const userID = "usr_alex"
	const originalEmail = "alex@delino.io"
	tests := []struct {
		name      string
		email     string
		wantReuse bool
	}{
		{name: "changed", email: "alex.new@delino.io"},
		{name: "unchanged", email: originalEmail, wantReuse: true},
		{name: "case only", email: "Alex@Delino.io", wantReuse: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testenv.New(t)
			ctx := context.Background()
			user := directory.User{PrimaryEmail: originalEmail, EmailVerified: true, Name: "Alex Kim"}
			env.Directory.Set(userID, user)
			accountClient := env.AccountClient(env.Issuer.UserToken(t, userID))

			env.Email.SetErr(email.ErrAcceptanceUnknown)
			_, err := accountClient.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
			assertCode(t, err, connect.CodeUnavailable)

			var pendingID, pendingPayload string
			if err := env.DB.Pool.QueryRow(ctx, `SELECT export_id::text, payload FROM account_data_exports
				WHERE user_id = $1 AND status = 'pending'`, userID).Scan(&pendingID, &pendingPayload); err != nil {
				t.Fatalf("read pending export: %v", err)
			}

			user.PrimaryEmail = tt.email
			env.Directory.Set(userID, user)
			env.Email.SetErr(nil)
			resp, err := accountClient.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
			if err != nil {
				t.Fatalf("retry RequestDataExport: %v", err)
			}
			export := resp.Msg.GetExport()
			exportID := export.GetExportId()
			if exportID == "" || export.GetStatus() != accountsv1.AccountDataExportStatus_ACCOUNT_DATA_EXPORT_STATUS_COMPLETED {
				t.Fatalf("unexpected export response: %v", export)
			}

			wantEmail, wantOldStatus := tt.email, "failed"
			if tt.wantReuse {
				wantEmail, wantOldStatus = originalEmail, "completed"
			}
			msgs := env.Email.Messages()
			if len(msgs) != 1 {
				t.Fatalf("sent %d emails, want 1", len(msgs))
			}
			if msgs[0].To != wantEmail || msgs[0].IdempotencyKey != "account-data-export/"+exportID {
				t.Fatalf("sent email to %q with idempotency key %q, want recipient %q and key for export %q",
					msgs[0].To, msgs[0].IdempotencyKey, wantEmail, exportID)
			}
			if reused := exportID == pendingID; reused != tt.wantReuse {
				t.Fatalf("reused pending export ID = %t, want %t", reused, tt.wantReuse)
			}
			if tt.wantReuse {
				if pendingPayload == "" || !strings.Contains(msgs[0].Text, pendingPayload) {
					t.Fatal("retried email did not preserve the pending payload")
				}
			} else if !strings.Contains(msgs[0].Text, `"primary_email": "`+tt.email+`"`) || strings.Contains(msgs[0].Text, originalEmail) {
				t.Fatal("replacement email did not use the current primary email in its payload")
			}

			var oldStatus, oldRecipient, oldPayload string
			var leaseCleared, tokenCleared bool
			if err := env.DB.Pool.QueryRow(ctx, `SELECT status, recipient_email, payload, lease_until IS NULL, attempt_token IS NULL
				FROM account_data_exports WHERE export_id = $1`, pendingID).
				Scan(&oldStatus, &oldRecipient, &oldPayload, &leaseCleared, &tokenCleared); err != nil {
				t.Fatalf("read original export after retry: %v", err)
			}
			if oldStatus != wantOldStatus || oldRecipient != "" || oldPayload != "" || !leaseCleared || !tokenCleared {
				t.Fatalf("expected original export to be %s with cleared delivery fields, got status %s and cleared recipient=%t payload=%t lease=%t token=%t",
					wantOldStatus, oldStatus, oldRecipient == "", oldPayload == "", leaseCleared, tokenCleared)
			}
		})
	}
}

func TestAccountDeletionPreconditionsAndCleanup(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()

	alexBilling := env.User("usr_alex", "alex@delino.io", "Alex Kim")
	bobBilling := env.User("usr_bob", "bob@delino.io", "Bob Lee")
	alexAccount := env.AccountClient(env.Issuer.UserToken(t, "usr_alex"))

	// Save profile & preferences for Alex.
	if _, err := alexAccount.UpdateProfile(ctx, connect.NewRequest(&accountsv1.UpdateProfileRequest{
		DisplayName: "Alex Kim",
		Username:    "alexkim",
	})); err != nil {
		t.Fatalf("UpdateProfile: %v", err)
	}

	// Alex creates a billing account and becomes its owner.
	owned, err := alexBilling.CreateBillingAccount(ctx, connect.NewRequest(&accountsv1.CreateBillingAccountRequest{
		Name: "Acme Robotics",
	}))
	if err != nil {
		t.Fatalf("CreateBillingAccount: %v", err)
	}
	billingID := owned.Msg.BillingAccount.BillingAccountId

	// Deletion status reports 1 blocker; DeleteAccount fails with failed_precondition.
	status, err := alexAccount.GetAccountDeletionStatus(ctx, connect.NewRequest(&accountsv1.GetAccountDeletionStatusRequest{}))
	if err != nil {
		t.Fatalf("GetAccountDeletionStatus: %v", err)
	}
	if status.Msg.CanDelete || len(status.Msg.BlockingBillingAccounts) != 1 || status.Msg.BlockingBillingAccounts[0].BillingAccountId != billingID {
		t.Fatalf("expected 1 blocker, got: %+v", status.Msg)
	}
	_, err = alexAccount.DeleteAccount(ctx, connect.NewRequest(&accountsv1.DeleteAccountRequest{}))
	assertCode(t, err, connect.CodeFailedPrecondition)

	// Invite Bob and transfer ownership so Alex becomes an admin.
	if _, err := alexBilling.CreateInvitation(ctx, connect.NewRequest(&accountsv1.CreateInvitationRequest{
		BillingAccountId: billingID,
		Email:            "bob@delino.io",
		Role:             accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_ADMIN,
	})); err != nil {
		t.Fatalf("CreateInvitation: %v", err)
	}
	token := env.InvitationToken("bob@delino.io")
	if _, err := bobBilling.AcceptInvitation(ctx, connect.NewRequest(&accountsv1.AcceptInvitationRequest{
		InvitationToken: token,
	})); err != nil {
		t.Fatalf("AcceptInvitation: %v", err)
	}
	if _, err := alexBilling.TransferOwnership(ctx, connect.NewRequest(&accountsv1.TransferOwnershipRequest{
		BillingAccountId: billingID,
		UserId:           "usr_bob",
	})); err != nil {
		t.Fatalf("TransferOwnership: %v", err)
	}

	// Now deletion status reports can_delete = true.
	status, err = alexAccount.GetAccountDeletionStatus(ctx, connect.NewRequest(&accountsv1.GetAccountDeletionStatusRequest{}))
	if err != nil {
		t.Fatalf("GetAccountDeletionStatus after transfer: %v", err)
	}
	if !status.Msg.CanDelete || len(status.Msg.BlockingBillingAccounts) != 0 {
		t.Fatalf("expected can_delete=true, got: %+v", status.Msg)
	}

	// Transient Logto delete failure rolls back cleanly without deleting local state.
	env.Directory.DeleteErr = errors.New("logto unavailable")
	_, err = alexAccount.DeleteAccount(ctx, connect.NewRequest(&accountsv1.DeleteAccountRequest{}))
	assertCode(t, err, connect.CodeUnavailable)
	env.Directory.DeleteErr = nil

	// Retry succeeds, removes Alex's non-owner membership, clears profile, and deletes Logto user.
	if _, err := alexAccount.DeleteAccount(ctx, connect.NewRequest(&accountsv1.DeleteAccountRequest{})); err != nil {
		t.Fatalf("DeleteAccount: %v", err)
	}
	if !env.Directory.Deleted("usr_alex") {
		t.Fatalf("expected usr_alex to be deleted from directory")
	}

	members, err := bobBilling.ListMembers(ctx, connect.NewRequest(&accountsv1.ListMembersRequest{
		BillingAccountId: billingID,
	}))
	if err != nil {
		t.Fatalf("ListMembers: %v", err)
	}
	if len(members.Msg.Members) != 1 || members.Msg.Members[0].UserId != "usr_bob" {
		t.Fatalf("expected only usr_bob to remain, got: %+v", members.Msg.Members)
	}
}

func TestAccountDeletionBlocksOnConcurrentOwnershipTransfer(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.WithMinPoolConns(3))
	ctx := context.Background()

	bobBilling := env.User("usr_bob", "bob@delino.io", "Bob Lee")
	alexBilling := env.User("usr_alex", "alex@delino.io", "Alex Kim")
	alexAccount := env.AccountClient(env.Issuer.UserToken(t, "usr_alex"))

	owned, err := bobBilling.CreateBillingAccount(ctx, connect.NewRequest(&accountsv1.CreateBillingAccountRequest{
		Name: "Concurrent Transfer Co",
	}))
	if err != nil {
		t.Fatalf("CreateBillingAccount: %v", err)
	}
	billingID := owned.Msg.BillingAccount.BillingAccountId

	// Add Alex as admin.
	if _, err := bobBilling.CreateInvitation(ctx, connect.NewRequest(&accountsv1.CreateInvitationRequest{
		BillingAccountId: billingID,
		Email:            "alex@delino.io",
		Role:             accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_ADMIN,
	})); err != nil {
		t.Fatalf("CreateInvitation: %v", err)
	}
	if _, err := alexBilling.AcceptInvitation(ctx, connect.NewRequest(&accountsv1.AcceptInvitationRequest{
		InvitationToken: env.InvitationToken("alex@delino.io"),
	})); err != nil {
		t.Fatalf("AcceptInvitation: %v", err)
	}

	// Hold the billing account row lock in a transaction simulating a
	// concurrent TransferOwnership that promotes Alex from admin to owner.
	tx, err := env.DB.Pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin transfer tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var locked int
	if err := tx.QueryRow(ctx, `SELECT 1 FROM billing_accounts WHERE billing_account_id = $1 FOR UPDATE`, billingID).Scan(&locked); err != nil {
		t.Fatalf("lock billing account: %v", err)
	}

	// Start DeleteAccount while Alex is still an admin in the committed
	// snapshot; it must wait on the billing account row lock.
	deleteErrCh := make(chan error, 1)
	go func() {
		_, err := alexAccount.DeleteAccount(ctx, connect.NewRequest(&accountsv1.DeleteAccountRequest{}))
		deleteErrCh <- err
	}()

	// Wait until DeleteAccount is actually blocked waiting on our transaction.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		err := env.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database()
				AND wait_event_type = 'Lock'
				AND query LIKE '%FOR UPDATE%'`).Scan(&waiting)
		if err != nil {
			t.Fatalf("check waiting query: %v", err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for DeleteAccount to block on billing_accounts lock")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Promote Alex to owner and commit before releasing the lock.
	if _, err := tx.Exec(ctx, `UPDATE billing_account_members SET role = 'admin' WHERE billing_account_id = $1 AND user_id = 'usr_bob'`, billingID); err != nil {
		t.Fatalf("demote bob: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE billing_account_members SET role = 'owner' WHERE billing_account_id = $1 AND user_id = 'usr_alex'`, billingID); err != nil {
		t.Fatalf("promote alex: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit ownership transfer: %v", err)
	}

	// DeleteAccount must re-read Alex's promoted owner role and reject deletion.
	err = <-deleteErrCh
	assertCode(t, err, connect.CodeFailedPrecondition)

	if env.Directory.Deleted("usr_alex") {
		t.Fatalf("expected usr_alex NOT to be deleted from directory")
	}
	got, err := alexBilling.GetBillingAccount(ctx, connect.NewRequest(&accountsv1.GetBillingAccountRequest{
		BillingAccountId: billingID,
	}))
	if err != nil {
		t.Fatalf("GetBillingAccount: %v", err)
	}
	if got.Msg.BillingAccount.CallerRole != accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER {
		t.Fatalf("expected usr_alex to remain owner, got %v", got.Msg.BillingAccount.CallerRole)
	}
}

func TestAccountDeletionDurableWorkerRecovery(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()

	bobBilling := env.User("usr_bob", "bob@delino.io", "Bob Lee")
	alexBilling := env.User("usr_alex", "alex@delino.io", "Alex Kim")
	alexAccount := env.AccountClient(env.Issuer.UserToken(t, "usr_alex"))

	// Create profile, preferences, and a non-owner billing membership for Alex.
	if _, err := alexAccount.UpdateProfile(ctx, connect.NewRequest(&accountsv1.UpdateProfileRequest{
		DisplayName: "Alex Kim",
		Username:    "alexdurable",
	})); err != nil {
		t.Fatalf("UpdateProfile: %v", err)
	}
	if _, err := alexAccount.UpdatePreferences(ctx, connect.NewRequest(&accountsv1.UpdatePreferencesRequest{
		Appearance: accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_DARK,
	})); err != nil {
		t.Fatalf("UpdatePreferences: %v", err)
	}

	owned, err := bobBilling.CreateBillingAccount(ctx, connect.NewRequest(&accountsv1.CreateBillingAccountRequest{
		Name: "Worker Recovery Co",
	}))
	if err != nil {
		t.Fatalf("CreateBillingAccount: %v", err)
	}
	billingID := owned.Msg.BillingAccount.BillingAccountId

	if _, err := bobBilling.CreateInvitation(ctx, connect.NewRequest(&accountsv1.CreateInvitationRequest{
		BillingAccountId: billingID,
		Email:            "alex@delino.io",
		Role:             accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_ADMIN,
	})); err != nil {
		t.Fatalf("CreateInvitation: %v", err)
	}
	if _, err := alexBilling.AcceptInvitation(ctx, connect.NewRequest(&accountsv1.AcceptInvitationRequest{
		InvitationToken: env.InvitationToken("alex@delino.io"),
	})); err != nil {
		t.Fatalf("AcceptInvitation: %v", err)
	}

	// Simulate DeleteAccount persisting the durable deletion job, then failing
	// before local cleanup finishes (e.g. process stop / network failure after
	// Logto deletion).
	env.Directory.DeleteErr = errors.New("logto response lost")
	_, err = alexAccount.DeleteAccount(ctx, connect.NewRequest(&accountsv1.DeleteAccountRequest{}))
	assertCode(t, err, connect.CodeUnavailable)

	// While deletion is pending, nobody can transfer ownership to Alex and
	// Alex cannot create a new billing account.
	_, err = bobBilling.TransferOwnership(ctx, connect.NewRequest(&accountsv1.TransferOwnershipRequest{
		BillingAccountId: billingID,
		UserId:           "usr_alex",
	}))
	assertCode(t, err, connect.CodeFailedPrecondition)

	_, err = alexBilling.CreateBillingAccount(ctx, connect.NewRequest(&accountsv1.CreateBillingAccountRequest{
		Name: "Should Fail",
	}))
	assertCode(t, err, connect.CodeFailedPrecondition)

	// Simulate the Logto identity already having been deleted so the user
	// cannot authenticate again to retry. The background worker must finish
	// local cleanup on its own.
	env.Directory.DeleteErr = nil
	if err := env.Directory.DeleteUser(ctx, "usr_alex"); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}

	env.Billing.RunOnce(ctx)

	members, err := bobBilling.ListMembers(ctx, connect.NewRequest(&accountsv1.ListMembersRequest{
		BillingAccountId: billingID,
	}))
	if err != nil {
		t.Fatalf("ListMembers: %v", err)
	}
	if len(members.Msg.Members) != 1 || members.Msg.Members[0].UserId != "usr_bob" {
		t.Fatalf("expected worker to remove usr_alex membership, got: %+v", members.Msg.Members)
	}

	var profileCount, prefCount, auditCount, pendingCount int
	if err := env.DB.Pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM account_profiles WHERE user_id = 'usr_alex'),
		(SELECT count(*) FROM account_preferences WHERE user_id = 'usr_alex'),
		(SELECT count(*) FROM account_audit_events WHERE user_id = 'usr_alex' AND kind = 'account_deleted'),
		(SELECT count(*) FROM account_deletions WHERE user_id = 'usr_alex' AND complete_time IS NULL)`).
		Scan(&profileCount, &prefCount, &auditCount, &pendingCount); err != nil {
		t.Fatalf("verify local cleanup: %v", err)
	}
	if profileCount != 0 || prefCount != 0 || auditCount != 1 || pendingCount != 0 {
		t.Fatalf("unexpected post-recovery counts: profile=%d pref=%d audit=%d pending=%d",
			profileCount, prefCount, auditCount, pendingCount)
	}

	// A second worker pass is an idempotent no-op.
	env.Billing.RunOnce(ctx)
	var auditCountAfter int
	if err := env.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM account_audit_events WHERE user_id = 'usr_alex' AND kind = 'account_deleted'`).Scan(&auditCountAfter); err != nil {
		t.Fatalf("recheck audit count: %v", err)
	}
	if auditCountAfter != 1 {
		t.Fatalf("expected exactly 1 account_deleted audit event after idempotent retry, got %d", auditCountAfter)
	}
}

func TestAccountWritesRejectedOnceDeletionRecorded(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.WithMinPoolConns(4))
	ctx := context.Background()

	_ = env.User("usr_alex", "alex@delino.io", "Alex Kim")
	_ = env.User("usr_bob", "bob@delino.io", "Bob Lee")
	alexAccount := env.AccountClient(env.Issuer.UserToken(t, "usr_alex"))
	bobAccount := env.AccountClient(env.Issuer.UserToken(t, "usr_bob"))

	// Seed profile and preferences before deletion.
	if _, err := alexAccount.UpdateProfile(ctx, connect.NewRequest(&accountsv1.UpdateProfileRequest{
		DisplayName: "Alex Kim",
		Username:    "alexgone",
	})); err != nil {
		t.Fatalf("initial UpdateProfile: %v", err)
	}
	if _, err := alexAccount.UpdatePreferences(ctx, connect.NewRequest(&accountsv1.UpdatePreferencesRequest{
		Language:   "en",
		Appearance: accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_LIGHT,
	})); err != nil {
		t.Fatalf("initial UpdatePreferences: %v", err)
	}

	// Simulate an in-flight CompleteAccountDeletion holding the exclusive
	// account_delete advisory lock while profile and preference writes race.
	tx, err := env.DB.Pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin deletion lock tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('account_delete:' || $1, 0))`, "usr_alex"); err != nil {
		t.Fatalf("acquire account_delete lock: %v", err)
	}

	profileErrCh := make(chan error, 1)
	go func() {
		_, err := alexAccount.UpdateProfile(ctx, connect.NewRequest(&accountsv1.UpdateProfileRequest{
			DisplayName: "Alex Resurrected",
			Username:    "alexgone",
		}))
		profileErrCh <- err
	}()
	prefErrCh := make(chan error, 1)
	go func() {
		_, err := alexAccount.UpdatePreferences(ctx, connect.NewRequest(&accountsv1.UpdatePreferencesRequest{
			Language:   "ko",
			Appearance: accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_DARK,
		}))
		prefErrCh <- err
	}()

	// Wait until both writers are waiting on the account_delete advisory lock.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		err := env.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database()
				AND wait_event_type = 'Lock'
				AND query LIKE '%account_delete:%'`).Scan(&waiting)
		if err != nil {
			t.Fatalf("query waiting locks: %v", err)
		}
		if waiting >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for UpdateProfile and UpdatePreferences to block on account_delete lock (waiting=%d)", waiting)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Finish deletion in the lock-holding transaction and commit.
	now := env.Clock.Now()
	if _, err := tx.Exec(ctx, `DELETE FROM account_profiles WHERE user_id = 'usr_alex'`); err != nil {
		t.Fatalf("delete profile: %v", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM account_preferences WHERE user_id = 'usr_alex'`); err != nil {
		t.Fatalf("delete preferences: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO account_deletions (user_id, request_time, complete_time) VALUES ('usr_alex', $1, $1)`, now); err != nil {
		t.Fatalf("insert completed deletion: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit completed deletion: %v", err)
	}

	assertCode(t, <-profileErrCh, connect.CodeFailedPrecondition)
	assertCode(t, <-prefErrCh, connect.CodeFailedPrecondition)

	// A stale directory profile can still be returned after deletion.
	env.Directory.Set("usr_alex", directory.User{
		Name:     "Alex\nGone",
		Username: "alexgone",
		Avatar:   "  https://cdn.example.test/alex.png  ",
	})
	got, err := alexAccount.GetProfile(ctx, connect.NewRequest(&accountsv1.GetProfileRequest{}))
	if err != nil {
		t.Fatalf("GetProfile after deletion: %v", err)
	}
	if profile := got.Msg.Profile; profile.DisplayName != "" || profile.Username != "" || profile.AvatarUrl != "https://cdn.example.test/alex.png" {
		t.Fatalf("unexpected profile after deletion: %+v", profile)
	}

	// Subsequent writes with an unexpired JWT must also be rejected.
	_, err = alexAccount.UpdateProfile(ctx, connect.NewRequest(&accountsv1.UpdateProfileRequest{
		DisplayName: "Alex Again",
		Username:    "alexgone",
	}))
	assertCode(t, err, connect.CodeFailedPrecondition)

	_, err = alexAccount.UpdatePreferences(ctx, connect.NewRequest(&accountsv1.UpdatePreferencesRequest{
		Appearance: accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_DARK,
	}))
	assertCode(t, err, connect.CodeFailedPrecondition)

	_, err = alexAccount.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
	assertCode(t, err, connect.CodeFailedPrecondition)

	// Confirm no personal data rows were recreated and the username is free.
	var profileCount, prefCount, exportCount int
	if err := env.DB.Pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM account_profiles WHERE user_id = 'usr_alex'),
		(SELECT count(*) FROM account_preferences WHERE user_id = 'usr_alex'),
		(SELECT count(*) FROM account_data_exports WHERE user_id = 'usr_alex')`).
		Scan(&profileCount, &prefCount, &exportCount); err != nil {
		t.Fatalf("check post-deletion counts: %v", err)
	}
	if profileCount != 0 || prefCount != 0 || exportCount != 0 {
		t.Fatalf("expected zero rows after deletion, got profile=%d pref=%d export=%d",
			profileCount, prefCount, exportCount)
	}

	if _, err := bobAccount.UpdateProfile(ctx, connect.NewRequest(&accountsv1.UpdateProfileRequest{
		DisplayName: "Bob Lee",
		Username:    "alexgone",
	})); err != nil {
		t.Fatalf("expected released username to be claimable by another user: %v", err)
	}
}

func TestAccountDataExportSerializesConcurrentDeliveryAndFencesStaleRejection(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.WithMinPoolConns(3))
	ctx := context.Background()

	_ = env.User("usr_alex", "alex@delino.io", "Alex Kim")
	accountClient := env.AccountClient(env.Issuer.UserToken(t, "usr_alex"))

	// Phase 1: While a first delivery holds the active lease, a concurrent
	// RequestDataExport is rejected without sending a second concurrent email.
	firstEntered := make(chan struct{})
	releaseFirst := make(chan error, 1)
	defer close(releaseFirst)
	var sendCalls atomic.Int32
	env.Email.SetSendHook(func(_ context.Context, _ email.Message) error {
		if sendCalls.Add(1) == 1 {
			close(firstEntered)
			return <-releaseFirst
		}
		return nil
	})
	defer env.Email.SetSendHook(nil)

	firstErrCh := make(chan error, 1)
	go func() {
		_, err := accountClient.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
		firstErrCh <- err
	}()
	<-firstEntered

	// A change of address does not bypass an active delivery lease.
	env.Directory.Set("usr_alex", directory.User{PrimaryEmail: "alex.new@delino.io", EmailVerified: true, Name: "Alex Kim"})
	_, err := accountClient.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
	assertCode(t, err, connect.CodeUnavailable)
	if got := sendCalls.Load(); got != 1 {
		t.Fatalf("expected concurrent request not to invoke email.Send while lease is active, got %d calls", got)
	}

	// Phase 2: Simulate the first attempt stalling past its 30s delivery lease.
	// A retry after lease expiry reclaims the pending export with a new fencing
	// token. Even if the stalled first attempt then receives an explicit
	// rejection, its fenced update must NOT mark the export failed, and the
	// second attempt's successful delivery must complete the export, record the
	// audit event, expose it in deletion status, and count it toward the daily
	// rate limit.
	env.Directory.Set("usr_alex", directory.User{PrimaryEmail: "alex@delino.io", EmailVerified: true, Name: "Alex Kim"})
	env.Clock.Advance(31 * time.Second)

	secondEntered := make(chan struct{})
	releaseSecond := make(chan error, 1)
	defer close(releaseSecond)
	env.Email.SetSendHook(func(_ context.Context, _ email.Message) error {
		sendCalls.Add(1)
		close(secondEntered)
		return <-releaseSecond
	})

	secondRespCh := make(chan *connect.Response[accountsv1.RequestDataExportResponse], 1)
	secondErrCh := make(chan error, 1)
	go func() {
		resp, err := accountClient.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
		secondRespCh <- resp
		secondErrCh <- err
	}()
	<-secondEntered

	// First attempt now fails with an explicit rejection after the second
	// attempt already reclaimed the export.
	releaseFirst <- errors.New("stale provider rejection")
	assertCode(t, <-firstErrCh, connect.CodeUnavailable)

	// The pending export must NOT have been flipped to failed by the stale
	// rejection.
	var statusBeforeSecondFinishes string
	if err := env.DB.Pool.QueryRow(ctx, `SELECT status FROM account_data_exports WHERE user_id = 'usr_alex'`).Scan(&statusBeforeSecondFinishes); err != nil {
		t.Fatalf("read status after stale rejection: %v", err)
	}
	if statusBeforeSecondFinishes != "pending" {
		t.Fatalf("expected status to remain pending after stale rejection, got %q", statusBeforeSecondFinishes)
	}

	// Second attempt succeeds and completes the export.
	releaseSecond <- nil
	if err := <-secondErrCh; err != nil {
		t.Fatalf("second RequestDataExport failed: %v", err)
	}
	secondResp := <-secondRespCh
	exportID := secondResp.Msg.Export.ExportId

	var finalStatus string
	var auditCount int
	if err := env.DB.Pool.QueryRow(ctx, `SELECT
		(SELECT status FROM account_data_exports WHERE export_id = $1),
		(SELECT count(*) FROM account_audit_events WHERE user_id = 'usr_alex' AND kind = 'account_data_export_requested')`,
		exportID).Scan(&finalStatus, &auditCount); err != nil {
		t.Fatalf("read final export state: %v", err)
	}
	if finalStatus != "completed" || auditCount != 1 {
		t.Fatalf("expected finalStatus=completed and auditCount=1, got status=%q auditCount=%d", finalStatus, auditCount)
	}

	delStatus, err := accountClient.GetAccountDeletionStatus(ctx, connect.NewRequest(&accountsv1.GetAccountDeletionStatusRequest{}))
	if err != nil {
		t.Fatalf("GetAccountDeletionStatus: %v", err)
	}
	if delStatus.Msg.LatestExport == nil || delStatus.Msg.LatestExport.ExportId != exportID {
		t.Fatalf("expected LatestExport=%q in deletion status, got %+v", exportID, delStatus.Msg.LatestExport)
	}

	// That completed export plus 2 more reach the 3/day limit.
	env.Email.SetSendHook(nil)
	for i := range 2 {
		if _, err := accountClient.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{})); err != nil {
			t.Fatalf("RequestDataExport #%d: %v", i+2, err)
		}
	}
	_, err = accountClient.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
	assertCode(t, err, connect.CodeResourceExhausted)
}
