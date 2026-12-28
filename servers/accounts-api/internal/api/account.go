// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
)

// AccountHandler implements delino.accounts.v1.AccountService.
type AccountHandler struct {
	*Service
}

const (
	minUsernameLength       = 3
	maxUsernameLength       = 32
	maxAvatarURLBytes       = 2048
	maxAvatarDataURIBytes   = 512 * 1024
	maxTimeZoneBytes        = 100
	dataExportRateLimit     = 3
	dataExportRateWindow    = 24 * time.Hour
	dataExportDeliveryLease = 30 * time.Second
	pgErrUniqueViolation    = "23505"
	usernameUniqueIndexName = "account_profiles_username_unique"
)

var supportedAccountLanguages = map[string]bool{
	"en":      true,
	"ko":      true,
	"ja":      true,
	"zh-Hans": true,
	"es":      true,
	"fr":      true,
	"de":      true,
	"pt-BR":   true,
}

func accountDisplayName(value string) (string, error) {
	name := strings.TrimSpace(value)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxNameCodePoints {
		return "", invalidArgument("display_name must have 1 to 100 characters")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", invalidArgument("display_name must not contain control characters")
		}
	}
	return name, nil
}

func accountUsername(value string) (string, error) {
	username := strings.TrimSpace(value)
	if username == "" {
		return "", nil
	}
	if len(username) < minUsernameLength || len(username) > maxUsernameLength {
		return "", invalidArgument("username must be 3 to 32 lowercase letters, digits, hyphens or underscores")
	}
	isAlnum := func(b byte) bool {
		return ('a' <= b && b <= 'z') || ('0' <= b && b <= '9')
	}
	if !isAlnum(username[0]) || !isAlnum(username[len(username)-1]) {
		return "", invalidArgument("username must start and end with a lowercase letter or digit")
	}
	for i := 0; i < len(username); i++ {
		b := username[i]
		if !isAlnum(b) && b != '-' && b != '_' {
			return "", invalidArgument("username must use only lowercase letters, digits, hyphens or underscores")
		}
	}
	return username, nil
}

func accountAvatarURL(value string) (string, error) {
	avatar := strings.TrimSpace(value)
	if avatar == "" {
		return "", nil
	}
	for _, r := range avatar {
		if unicode.IsControl(r) {
			return "", invalidArgument("avatar_url must not contain control characters")
		}
	}
	if strings.HasPrefix(avatar, "data:") {
		if len(avatar) > maxAvatarDataURIBytes {
			return "", invalidArgument("avatar_url data URI exceeds 512 KiB")
		}
		var encoded string
		switch {
		case strings.HasPrefix(avatar, "data:image/png;base64,"):
			encoded = strings.TrimPrefix(avatar, "data:image/png;base64,")
		case strings.HasPrefix(avatar, "data:image/jpeg;base64,"):
			encoded = strings.TrimPrefix(avatar, "data:image/jpeg;base64,")
		case strings.HasPrefix(avatar, "data:image/webp;base64,"):
			encoded = strings.TrimPrefix(avatar, "data:image/webp;base64,")
		default:
			return "", invalidArgument("avatar_url data URI must be a base64 PNG, JPEG or WebP image")
		}
		if encoded == "" {
			return "", invalidArgument("avatar_url data URI must not be empty")
		}
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(decoded) == 0 {
			return "", invalidArgument("avatar_url data URI must contain valid base64 data")
		}
		return avatar, nil
	}
	if len(avatar) > maxAvatarURLBytes {
		return "", invalidArgument("avatar_url must be at most 2048 bytes")
	}
	parsed, err := url.Parse(avatar)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return "", invalidArgument("avatar_url must be an https URL or an image data URI")
	}
	return avatar, nil
}

func accountLanguage(value string) (string, error) {
	lang := strings.TrimSpace(value)
	if lang == "" {
		return "", nil
	}
	if !supportedAccountLanguages[lang] {
		return "", invalidArgument("language must be a supported BCP-47 tag")
	}
	return lang, nil
}

func accountTimeZone(value string) (string, error) {
	tz := strings.TrimSpace(value)
	if tz == "" {
		return "", nil
	}
	if len(tz) > maxTimeZoneBytes || tz == "Local" || !utf8.ValidString(tz) {
		return "", invalidArgument("time_zone must be a valid IANA time zone")
	}
	for _, r := range tz {
		if unicode.IsControl(r) {
			return "", invalidArgument("time_zone must be a valid IANA time zone")
		}
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return "", invalidArgument("time_zone must be a valid IANA time zone")
	}
	return tz, nil
}

func appearanceToDB(v accountsv1.AccountAppearance) (string, error) {
	switch v {
	case accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_SYSTEM:
		return "system", nil
	case accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_LIGHT:
		return "light", nil
	case accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_DARK:
		return "dark", nil
	default:
		return "", invalidArgument("appearance must be system, light or dark")
	}
}

func appearanceFromDB(v string) accountsv1.AccountAppearance {
	switch v {
	case "light":
		return accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_LIGHT
	case "dark":
		return accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_DARK
	default:
		return accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_SYSTEM
	}
}

func (s *Service) lookupDirectoryUser(ctx context.Context, userID string) (directory.User, bool) {
	if s.directory == nil {
		return directory.User{}, false
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	user, err := s.directory.User(lookupCtx, userID)
	if err != nil {
		if !errors.Is(err, directory.ErrUserNotFound) {
			s.logger.WarnContext(ctx, "account_directory_lookup_failed",
				slog.String("user_id", userID),
				slog.Any("error", err))
		}
		return directory.User{}, false
	}
	return user, true
}

func (s *Service) recordAccountAudit(ctx context.Context, tx pgx.Tx, userID, kind string, details map[string]string, at time.Time) error {
	id, err := newID()
	if err != nil {
		return err
	}
	if details == nil {
		details = map[string]string{}
	}
	body, err := json.Marshal(details)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO account_audit_events (audit_event_id, user_id, kind, details, create_time)
		VALUES ($1, $2, $3, $4, $5)`,
		id, userID, kind, body, at)
	return err
}

func lockAndCheckAccountNotDeleting(ctx context.Context, tx pgx.Tx, userID string) (bool, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended('account_delete:' || $1, 0))`, userID); err != nil {
		return false, err
	}
	var deleting bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM account_deletions WHERE user_id = $1)`, userID).Scan(&deleting); err != nil {
		return false, err
	}
	return deleting, nil
}

func (h *AccountHandler) hydrateProfile(ctx context.Context, userID string, dirUser directory.User) (displayName, username, avatarURL string, createTime, updateTime time.Time, err error) {
	candidate := strings.ToLower(strings.TrimSpace(dirUser.Username))
	if candidate != "" {
		if _, vErr := accountUsername(candidate); vErr != nil {
			candidate = ""
		}
	}
	now := h.timestamp()
	initialCreate := now
	if !dirUser.CreatedAt.IsZero() {
		initialCreate = dirUser.CreatedAt.UTC().Truncate(time.Microsecond)
	}

	tx, err := h.db.Pool.Begin(ctx)
	if err != nil {
		return "", "", "", time.Time{}, time.Time{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	deleting, err := lockAndCheckAccountNotDeleting(ctx, tx, userID)
	if err != nil {
		return "", "", "", time.Time{}, time.Time{}, err
	}
	if deleting {
		return dirUser.Name, "", dirUser.Avatar, dirUser.CreatedAt, time.Time{}, nil
	}

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('account_profile:' || $1, 0))`, userID); err != nil {
		return "", "", "", time.Time{}, time.Time{}, err
	}

	// Reserve the directory username in account_profiles before exposing it so
	// hydration and UpdateProfile share one uniqueness namespace.
	err = tx.QueryRow(ctx, `INSERT INTO account_profiles (user_id, display_name, username, avatar_url, create_time, update_time)
		VALUES ($1, $2, $3, $4, $5, $5)
		ON CONFLICT DO NOTHING
		RETURNING display_name, username, avatar_url, create_time, update_time`,
		userID, dirUser.Name, candidate, dirUser.Avatar, initialCreate).
		Scan(&displayName, &username, &avatarURL, &createTime, &updateTime)
	if errors.Is(err, pgx.ErrNoRows) {
		// Either a concurrent request already created this user's row or
		// another user already claimed candidate in account_profiles.
		err = tx.QueryRow(ctx, `SELECT display_name, username, avatar_url, create_time, update_time
			FROM account_profiles WHERE user_id = $1`, userID).
			Scan(&displayName, &username, &avatarURL, &createTime, &updateTime)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `INSERT INTO account_profiles (user_id, display_name, username, avatar_url, create_time, update_time)
				VALUES ($1, $2, '', $3, $4, $4)
				ON CONFLICT (user_id) DO NOTHING
				RETURNING display_name, username, avatar_url, create_time, update_time`,
				userID, dirUser.Name, dirUser.Avatar, initialCreate).
				Scan(&displayName, &username, &avatarURL, &createTime, &updateTime)
			if errors.Is(err, pgx.ErrNoRows) {
				err = tx.QueryRow(ctx, `SELECT display_name, username, avatar_url, create_time, update_time
					FROM account_profiles WHERE user_id = $1`, userID).
					Scan(&displayName, &username, &avatarURL, &createTime, &updateTime)
			}
		}
	}
	if err != nil {
		return "", "", "", time.Time{}, time.Time{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", "", time.Time{}, time.Time{}, err
	}
	return displayName, username, avatarURL, createTime, updateTime, nil
}

func (h *AccountHandler) GetProfile(ctx context.Context, _ *connect.Request[accountsv1.GetProfileRequest]) (*connect.Response[accountsv1.GetProfileResponse], error) {
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	var displayName, username, avatarURL string
	var createTime, updateTime time.Time
	rowFound := true
	err = h.db.Pool.QueryRow(ctx, `SELECT display_name, username, avatar_url, create_time, update_time
		FROM account_profiles WHERE user_id = $1`, userID).
		Scan(&displayName, &username, &avatarURL, &createTime, &updateTime)
	if errors.Is(err, pgx.ErrNoRows) {
		rowFound = false
	} else if err != nil {
		return nil, h.internal(ctx, "get_profile", err)
	}

	dirUser, hasDir := h.lookupDirectoryUser(ctx, userID)
	if !rowFound && hasDir {
		displayName, username, avatarURL, createTime, updateTime, err = h.hydrateProfile(ctx, userID, dirUser)
		if err != nil {
			return nil, h.internal(ctx, "get_profile.hydrate", err)
		}
	}

	profile := &accountsv1.AccountProfile{
		UserId:        userID,
		DisplayName:   displayName,
		Username:      username,
		AvatarUrl:     avatarURL,
		PrimaryEmail:  dirUser.PrimaryEmail,
		EmailVerified: dirUser.EmailVerified,
	}
	if !createTime.IsZero() {
		profile.CreateTime = timestamppb.New(createTime)
	}
	if !updateTime.IsZero() {
		profile.UpdateTime = timestamppb.New(updateTime)
	}
	return connect.NewResponse(&accountsv1.GetProfileResponse{Profile: profile}), nil
}

func (h *AccountHandler) UpdateProfile(ctx context.Context, req *connect.Request[accountsv1.UpdateProfileRequest]) (*connect.Response[accountsv1.UpdateProfileResponse], error) {
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	displayName, err := accountDisplayName(req.Msg.DisplayName)
	if err != nil {
		return nil, err
	}
	username, err := accountUsername(req.Msg.Username)
	if err != nil {
		return nil, err
	}
	avatarURL, err := accountAvatarURL(req.Msg.AvatarUrl)
	if err != nil {
		return nil, err
	}

	tx, err := h.db.Pool.Begin(ctx)
	if err != nil {
		return nil, h.internal(ctx, "update_profile.begin", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	deleting, err := lockAndCheckAccountNotDeleting(ctx, tx, userID)
	if err != nil {
		return nil, h.internal(ctx, "update_profile.delete_lock", err)
	}
	if deleting {
		return nil, failedPrecondition("cannot update profile after account deletion has started")
	}

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('account_profile:' || $1, 0))`, userID); err != nil {
		return nil, h.internal(ctx, "update_profile.lock", err)
	}

	now := h.timestamp()
	var createTime, updateTime time.Time
	err = tx.QueryRow(ctx, `INSERT INTO account_profiles (user_id, display_name, username, avatar_url, create_time, update_time)
		VALUES ($1, $2, $3, $4, $5, $5)
		ON CONFLICT (user_id) DO UPDATE SET
			display_name = EXCLUDED.display_name,
			username = EXCLUDED.username,
			avatar_url = EXCLUDED.avatar_url,
			update_time = GREATEST(account_profiles.update_time, EXCLUDED.update_time)
		RETURNING create_time, update_time`,
		userID, displayName, username, avatarURL, now).
		Scan(&createTime, &updateTime)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgErrUniqueViolation && pgErr.ConstraintName == usernameUniqueIndexName {
			return nil, alreadyExists("username is already taken")
		}
		return nil, h.internal(ctx, "update_profile.upsert", err)
	}

	if err := h.recordAccountAudit(ctx, tx, userID, "account_profile_updated", map[string]string{
		"has_username": boolString(username != ""),
		"has_avatar":   boolString(avatarURL != ""),
	}, updateTime); err != nil {
		return nil, h.internal(ctx, "update_profile.audit", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, h.internal(ctx, "update_profile.commit", err)
	}
	h.logger.InfoContext(ctx, "account_profile_updated", slog.String("user_id", userID))

	dirUser, _ := h.lookupDirectoryUser(ctx, userID)
	return connect.NewResponse(&accountsv1.UpdateProfileResponse{
		Profile: &accountsv1.AccountProfile{
			UserId:        userID,
			DisplayName:   displayName,
			Username:      username,
			AvatarUrl:     avatarURL,
			PrimaryEmail:  dirUser.PrimaryEmail,
			EmailVerified: dirUser.EmailVerified,
			CreateTime:    timestamppb.New(createTime),
			UpdateTime:    timestamppb.New(updateTime),
		},
	}), nil
}

func (h *AccountHandler) GetPreferences(ctx context.Context, _ *connect.Request[accountsv1.GetPreferencesRequest]) (*connect.Response[accountsv1.GetPreferencesResponse], error) {
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	var lang, tz, appearance string
	var billingNotices, productUpdates bool
	var updateTime time.Time
	err = h.db.Pool.QueryRow(ctx, `SELECT language, time_zone, appearance,
			billing_and_account_notices_enabled, product_updates_enabled, update_time
		FROM account_preferences WHERE user_id = $1`, userID).
		Scan(&lang, &tz, &appearance, &billingNotices, &productUpdates, &updateTime)
	if errors.Is(err, pgx.ErrNoRows) {
		return connect.NewResponse(&accountsv1.GetPreferencesResponse{
			Preferences: &accountsv1.AccountPreferences{
				Language:                        "",
				TimeZone:                        "",
				Appearance:                      accountsv1.AccountAppearance_ACCOUNT_APPEARANCE_SYSTEM,
				BillingAndAccountNoticesEnabled: true,
				ProductUpdatesEnabled:           false,
			},
		}), nil
	}
	if err != nil {
		return nil, h.internal(ctx, "get_preferences", err)
	}
	return connect.NewResponse(&accountsv1.GetPreferencesResponse{
		Preferences: &accountsv1.AccountPreferences{
			Language:                        lang,
			TimeZone:                        tz,
			Appearance:                      appearanceFromDB(appearance),
			BillingAndAccountNoticesEnabled: billingNotices,
			ProductUpdatesEnabled:           productUpdates,
			UpdateTime:                      timestamppb.New(updateTime),
		},
	}), nil
}

func (h *AccountHandler) UpdatePreferences(ctx context.Context, req *connect.Request[accountsv1.UpdatePreferencesRequest]) (*connect.Response[accountsv1.UpdatePreferencesResponse], error) {
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	lang, err := accountLanguage(req.Msg.Language)
	if err != nil {
		return nil, err
	}
	tz, err := accountTimeZone(req.Msg.TimeZone)
	if err != nil {
		return nil, err
	}
	appearanceDB, err := appearanceToDB(req.Msg.Appearance)
	if err != nil {
		return nil, err
	}

	tx, err := h.db.Pool.Begin(ctx)
	if err != nil {
		return nil, h.internal(ctx, "update_preferences.begin", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	deleting, err := lockAndCheckAccountNotDeleting(ctx, tx, userID)
	if err != nil {
		return nil, h.internal(ctx, "update_preferences.delete_lock", err)
	}
	if deleting {
		return nil, failedPrecondition("cannot update preferences after account deletion has started")
	}

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('account_preferences:' || $1, 0))`, userID); err != nil {
		return nil, h.internal(ctx, "update_preferences.lock", err)
	}

	now := h.timestamp()
	var updateTime time.Time
	err = tx.QueryRow(ctx, `INSERT INTO account_preferences
			(user_id, language, time_zone, appearance, billing_and_account_notices_enabled, product_updates_enabled, update_time)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (user_id) DO UPDATE SET
			language = EXCLUDED.language,
			time_zone = EXCLUDED.time_zone,
			appearance = EXCLUDED.appearance,
			billing_and_account_notices_enabled = EXCLUDED.billing_and_account_notices_enabled,
			product_updates_enabled = EXCLUDED.product_updates_enabled,
			update_time = GREATEST(account_preferences.update_time, EXCLUDED.update_time)
		RETURNING update_time`,
		userID, lang, tz, appearanceDB,
		req.Msg.BillingAndAccountNoticesEnabled, req.Msg.ProductUpdatesEnabled, now).
		Scan(&updateTime)
	if err != nil {
		return nil, h.internal(ctx, "update_preferences.upsert", err)
	}

	if err := h.recordAccountAudit(ctx, tx, userID, "account_preferences_updated", map[string]string{
		"appearance": appearanceDB,
		"language":   lang,
	}, updateTime); err != nil {
		return nil, h.internal(ctx, "update_preferences.audit", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, h.internal(ctx, "update_preferences.commit", err)
	}
	h.logger.InfoContext(ctx, "account_preferences_updated", slog.String("user_id", userID))

	return connect.NewResponse(&accountsv1.UpdatePreferencesResponse{
		Preferences: &accountsv1.AccountPreferences{
			Language:                        lang,
			TimeZone:                        tz,
			Appearance:                      req.Msg.Appearance,
			BillingAndAccountNoticesEnabled: req.Msg.BillingAndAccountNoticesEnabled,
			ProductUpdatesEnabled:           req.Msg.ProductUpdatesEnabled,
			UpdateTime:                      timestamppb.New(updateTime),
		},
	}), nil
}

func (h *AccountHandler) ownedBillingAccounts(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, userID string) ([]*accountsv1.BlockingBillingAccount, error) {
	rows, err := q.Query(ctx, `SELECT ba.billing_account_id, ba.name
		FROM billing_account_members m
		JOIN billing_accounts ba ON ba.billing_account_id = m.billing_account_id
		WHERE m.user_id = $1 AND m.role = 'owner' AND ba.delete_time IS NULL
		ORDER BY ba.create_time ASC, ba.billing_account_id ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var blockers []*accountsv1.BlockingBillingAccount
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		blockers = append(blockers, &accountsv1.BlockingBillingAccount{
			BillingAccountId: id,
			Name:             name,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return blockers, nil
}

func (h *AccountHandler) GetAccountDeletionStatus(ctx context.Context, _ *connect.Request[accountsv1.GetAccountDeletionStatusRequest]) (*connect.Response[accountsv1.GetAccountDeletionStatusResponse], error) {
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	tx, err := h.db.Pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, h.internal(ctx, "get_deletion_status.begin", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	blockers, err := h.ownedBillingAccounts(ctx, tx, userID)
	if err != nil {
		return nil, h.internal(ctx, "get_deletion_status.blockers", err)
	}

	var latest *accountsv1.AccountDataExport
	var exportID, status string
	var createTime time.Time
	err = tx.QueryRow(ctx, `SELECT export_id::text, status, create_time
		FROM account_data_exports
		WHERE user_id = $1 AND status = 'completed'
		ORDER BY create_time DESC, export_id DESC
		LIMIT 1`, userID).
		Scan(&exportID, &status, &createTime)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, h.internal(ctx, "get_deletion_status.export", err)
	}
	if err == nil {
		latest = &accountsv1.AccountDataExport{
			ExportId:   exportID,
			Status:     accountsv1.AccountDataExportStatus_ACCOUNT_DATA_EXPORT_STATUS_COMPLETED,
			CreateTime: timestamppb.New(createTime),
		}
	}

	teamOwner, err := ownsTeam(ctx, tx, userID)
	if err != nil {
		return nil, h.internal(ctx, "get_deletion_status.teams", err)
	}
	linked, err := personalBillingLinked(ctx, tx, userID)
	if err != nil {
		return nil, h.internal(ctx, "get_deletion_status.personal_billing", err)
	}
	return connect.NewResponse(&accountsv1.GetAccountDeletionStatusResponse{
		CanDelete:               len(blockers) == 0 && !teamOwner && !linked,
		PersonalBillingLinked:   linked,
		BlockingBillingAccounts: blockers,
		LatestExport:            latest,
	}), nil
}

func (h *AccountHandler) RequestDataExport(ctx context.Context, _ *connect.Request[accountsv1.RequestDataExportRequest]) (*connect.Response[accountsv1.RequestDataExportResponse], error) {
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	if h.directory == nil || h.email == nil {
		return nil, unavailable("data export is not available right now")
	}
	dirUser, err := h.directory.User(ctx, userID)
	if err != nil {
		if errors.Is(err, directory.ErrUserNotFound) {
			return nil, failedPrecondition("a primary email address is required to export account data")
		}
		return nil, unavailable("could not verify your email address; try again in a moment")
	}
	if strings.TrimSpace(dirUser.PrimaryEmail) == "" {
		return nil, failedPrecondition("a primary email address is required to export account data")
	}

	// Persist the export request and its delivery identity before contacting
	// the email provider, or claim an existing idle pending export so retries
	// share the exact same idempotency key and payload and count toward the
	// daily rate limit. A per-attempt lease and fencing token serialize
	// delivery attempts so a rejected attempt cannot terminally fail an export
	// that another attempt can still deliver.
	var exportID, recipientEmail, payload string
	var exportTime time.Time
	reused := false
	attemptToken, err := newID()
	if err != nil {
		return nil, h.internal(ctx, "request_data_export.attempt_token", err)
	}

	tx, err := h.db.Pool.Begin(ctx)
	if err != nil {
		return nil, h.internal(ctx, "request_data_export.begin", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	deleting, err := lockAndCheckAccountNotDeleting(ctx, tx, userID)
	if err != nil {
		return nil, h.internal(ctx, "request_data_export.delete_lock", err)
	}
	if deleting {
		return nil, failedPrecondition("cannot export account data after account deletion has started")
	}

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('account_export:' || $1, 0))`, userID); err != nil {
		return nil, h.internal(ctx, "request_data_export.lock", err)
	}

	now := h.timestamp()
	leaseUntil := now.Add(dataExportDeliveryLease)
	var existingLease *time.Time
	err = tx.QueryRow(ctx, `SELECT export_id::text, recipient_email, payload, create_time, lease_until
		FROM account_data_exports
		WHERE user_id = $1 AND status = 'pending' AND create_time > $2
		ORDER BY create_time DESC, export_id DESC
		LIMIT 1
		FOR UPDATE`, userID, now.Add(-dataExportRateWindow)).
		Scan(&exportID, &recipientEmail, &payload, &exportTime, &existingLease)
	if err == nil {
		if existingLease != nil && existingLease.After(now) {
			return nil, unavailable("a data export is already in progress; try again in a moment")
		}
		if _, err := tx.Exec(ctx, `UPDATE account_data_exports
			SET lease_until = $2, attempt_token = $3, attempt_count = attempt_count + 1
			WHERE export_id = $1 AND status = 'pending'`,
			exportID, leaseUntil, attemptToken); err != nil {
			return nil, h.internal(ctx, "request_data_export.claim_pending", err)
		}
		reused = true
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, h.internal(ctx, "request_data_export.load_pending", err)
	}

	if !reused {
		var recentCount int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM account_data_exports
			WHERE user_id = $1 AND status IN ('pending', 'completed') AND create_time > $2`,
			userID, now.Add(-dataExportRateWindow)).
			Scan(&recentCount); err != nil {
			return nil, h.internal(ctx, "request_data_export.rate", err)
		}
		if recentCount >= dataExportRateLimit {
			return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("too many data export requests; try again later"))
		}

		payload, err = h.buildDataExportPayload(ctx, tx, userID, dirUser, now)
		if err != nil {
			return nil, h.internal(ctx, "request_data_export.payload", err)
		}
		exportID, err = newID()
		if err != nil {
			return nil, h.internal(ctx, "request_data_export.id", err)
		}
		recipientEmail = dirUser.PrimaryEmail
		exportTime = now

		if _, err := tx.Exec(ctx, `INSERT INTO account_data_exports
			(export_id, user_id, status, recipient_email, payload, lease_until, attempt_token, attempt_count, create_time)
			VALUES ($1, $2, 'pending', $3, $4, $5, $6, 1, $7)`,
			exportID, userID, recipientEmail, payload, leaseUntil, attemptToken, exportTime); err != nil {
			return nil, h.internal(ctx, "request_data_export.insert", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, h.internal(ctx, "request_data_export.commit_pending", err)
	}

	msg, err := email.AccountDataExportMessage(email.AccountDataExport{
		ExportID:   exportID,
		To:         recipientEmail,
		CreateTime: exportTime,
		Payload:    payload,
	})
	if err != nil {
		h.releaseOrFailDataExport(ctx, exportID, attemptToken, !reused)
		return nil, h.internal(ctx, "request_data_export.email_render", err)
	}

	sendErr := h.email.Send(ctx, msg)
	if errors.Is(sendErr, email.ErrAcceptanceUnknown) && ctx.Err() == nil {
		// Immediately replay once with the identical export ID, idempotency
		// key and payload to resolve an interrupted provider acknowledgement.
		replayErr := h.email.Send(ctx, msg)
		if replayErr == nil || errors.Is(replayErr, email.ErrIdempotencyPayloadConflict) {
			sendErr = replayErr
		} else {
			// A rejection on replay cannot rule out acceptance of the first
			// attempt, so keep ErrAcceptanceUnknown semantics and preserve the
			// pending row.
			sendErr = email.ErrAcceptanceUnknown
		}
	}

	if sendErr != nil && !errors.Is(sendErr, email.ErrIdempotencyPayloadConflict) {
		h.logger.WarnContext(ctx, "account_data_export_email_failed",
			slog.String("user_id", userID),
			slog.String("export_id", exportID),
			slog.Bool("reused", reused),
			slog.Bool("acceptance_unknown", errors.Is(sendErr, email.ErrAcceptanceUnknown)),
			slog.Any("error", sendErr))
		// Mark failed only when the provider explicitly rejected a brand-new
		// export attempt that still owns its fencing token. Otherwise release
		// the lease and keep the row pending for retry.
		markFailed := !reused && !errors.Is(sendErr, email.ErrAcceptanceUnknown)
		h.releaseOrFailDataExport(ctx, exportID, attemptToken, markFailed)
		return nil, unavailable("could not send the data export email; try again in a moment")
	}

	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := h.completeDataExport(settleCtx, userID, exportID, exportTime); err != nil {
		return nil, h.internal(ctx, "request_data_export.complete", err)
	}
	h.logger.InfoContext(ctx, "account_data_export_requested",
		slog.String("user_id", userID),
		slog.String("export_id", exportID))

	return connect.NewResponse(&accountsv1.RequestDataExportResponse{
		Export: &accountsv1.AccountDataExport{
			ExportId:   exportID,
			Status:     accountsv1.AccountDataExportStatus_ACCOUNT_DATA_EXPORT_STATUS_COMPLETED,
			CreateTime: timestamppb.New(exportTime),
		},
	}), nil
}

func (h *AccountHandler) releaseOrFailDataExport(ctx context.Context, exportID, attemptToken string, markFailed bool) {
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if markFailed {
		_, _ = h.db.Pool.Exec(settleCtx, `UPDATE account_data_exports
			SET status = 'failed', recipient_email = '', payload = '', lease_until = NULL, attempt_token = NULL
			WHERE export_id = $1 AND status = 'pending' AND attempt_token = $2`,
			exportID, attemptToken)
		return
	}
	_, _ = h.db.Pool.Exec(settleCtx, `UPDATE account_data_exports
		SET lease_until = NULL, attempt_token = NULL
		WHERE export_id = $1 AND status = 'pending' AND attempt_token = $2`,
		exportID, attemptToken)
}

func (h *AccountHandler) completeDataExport(ctx context.Context, userID, exportID string, exportTime time.Time) error {
	tx, err := h.db.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	deleting, err := lockAndCheckAccountNotDeleting(ctx, tx, userID)
	if err != nil {
		return err
	}
	if deleting {
		return tx.Commit(ctx)
	}

	tag, err := tx.Exec(ctx, `UPDATE account_data_exports
		SET status = 'completed', recipient_email = '', payload = '', lease_until = NULL, attempt_token = NULL
		WHERE export_id = $1 AND status = 'pending'`, exportID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		if err := h.recordAccountAudit(ctx, tx, userID, "account_data_export_requested", map[string]string{
			"export_id": exportID,
		}, exportTime); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (h *AccountHandler) buildDataExportPayload(ctx context.Context, tx pgx.Tx, userID string, dirUser directory.User, generatedAt time.Time) (string, error) {
	type exportedProfile struct {
		UserID       string `json:"user_id"`
		DisplayName  string `json:"display_name"`
		Username     string `json:"username,omitempty"`
		PrimaryEmail string `json:"primary_email,omitempty"`
	}
	type exportedPreferences struct {
		Language                        string `json:"language"`
		TimeZone                        string `json:"time_zone"`
		Appearance                      string `json:"appearance"`
		BillingAndAccountNoticesEnabled bool   `json:"billing_and_account_notices_enabled"`
		ProductUpdatesEnabled           bool   `json:"product_updates_enabled"`
	}
	type exportedMembership struct {
		BillingAccountID string `json:"billing_account_id"`
		Name             string `json:"name"`
		Role             string `json:"role"`
		JoinTime         string `json:"join_time"`
	}
	type exportedArchive struct {
		GeneratedAt        string               `json:"generated_at"`
		Profile            exportedProfile      `json:"profile"`
		Preferences        exportedPreferences  `json:"preferences"`
		BillingMemberships []exportedMembership `json:"billing_memberships"`
	}

	prof := exportedProfile{
		UserID:       userID,
		DisplayName:  dirUser.Name,
		PrimaryEmail: dirUser.PrimaryEmail,
	}
	var dbDisplayName, dbUsername string
	if err := tx.QueryRow(ctx, `SELECT display_name, username FROM account_profiles WHERE user_id = $1`, userID).
		Scan(&dbDisplayName, &dbUsername); err == nil {
		prof.DisplayName = dbDisplayName
		prof.Username = dbUsername
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	} else if candidate, vErr := accountUsername(strings.ToLower(strings.TrimSpace(dirUser.Username))); vErr == nil && candidate != "" {
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM account_profiles WHERE lower(username) = $1 AND user_id <> $2)`,
			candidate, userID).Scan(&taken); err != nil {
			return "", err
		}
		if !taken {
			prof.Username = candidate
		}
	}

	prefs := exportedPreferences{
		Appearance:                      "system",
		BillingAndAccountNoticesEnabled: true,
		ProductUpdatesEnabled:           false,
	}
	if err := tx.QueryRow(ctx, `SELECT language, time_zone, appearance,
			billing_and_account_notices_enabled, product_updates_enabled
		FROM account_preferences WHERE user_id = $1`, userID).
		Scan(&prefs.Language, &prefs.TimeZone, &prefs.Appearance,
			&prefs.BillingAndAccountNoticesEnabled, &prefs.ProductUpdatesEnabled); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}

	rows, err := tx.Query(ctx, `SELECT ba.billing_account_id, ba.name, m.role, m.create_time
		FROM billing_account_members m
		JOIN billing_accounts ba ON ba.billing_account_id = m.billing_account_id
		WHERE m.user_id = $1 AND ba.delete_time IS NULL
		ORDER BY ba.create_time ASC, ba.billing_account_id ASC`, userID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	memberships := make([]exportedMembership, 0)
	for rows.Next() {
		var m exportedMembership
		var joined time.Time
		if err := rows.Scan(&m.BillingAccountID, &m.Name, &m.Role, &joined); err != nil {
			return "", err
		}
		m.JoinTime = joined.UTC().Format(time.RFC3339)
		memberships = append(memberships, m)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}

	data, err := json.MarshalIndent(exportedArchive{
		GeneratedAt:        generatedAt.UTC().Format(time.RFC3339),
		Profile:            prof,
		Preferences:        prefs,
		BillingMemberships: memberships,
	}, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (h *AccountHandler) DeleteAccount(ctx context.Context, _ *connect.Request[accountsv1.DeleteAccountRequest]) (*connect.Response[accountsv1.DeleteAccountResponse], error) {
	userID, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}

	tx, err := h.db.Pool.Begin(ctx)
	if err != nil {
		return nil, h.internal(ctx, "delete_account.begin", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('account_delete:' || $1, 0))`, userID); err != nil {
		return nil, h.internal(ctx, "delete_account.lock", err)
	}

	var alreadyCompleted bool
	var deletionRecorded bool
	err = tx.QueryRow(ctx, `SELECT complete_time IS NOT NULL FROM account_deletions WHERE user_id = $1 FOR UPDATE`, userID).Scan(&alreadyCompleted)
	if err == nil {
		deletionRecorded = true
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, h.internal(ctx, "delete_account.load_deletion", err)
	}
	if alreadyCompleted {
		if err := tx.Commit(ctx); err != nil {
			return nil, h.internal(ctx, "delete_account.commit_completed", err)
		}
		return connect.NewResponse(&accountsv1.DeleteAccountResponse{}), nil
	}

	if err := removeAccountOrganizations(ctx, tx, userID, h.timestamp()); err != nil {
		return nil, h.internal(ctx, "delete_account.organizations", err)
	}

	// Lock all live billing accounts the caller belongs to in deterministic ID
	// order first, then read membership roles in a second statement. In
	// PostgreSQL READ COMMITTED, a single joined query with FOR UPDATE OF ba
	// re-evaluates only the locked billing_accounts row after a lock wait and
	// can keep the pre-wait snapshot of billing_account_members, missing a
	// concurrent TransferOwnership that promoted the caller to owner.
	lockRows, err := tx.Query(ctx, `SELECT ba.billing_account_id::text
		FROM billing_accounts ba
		WHERE ba.delete_time IS NULL
			AND EXISTS (
				SELECT 1 FROM billing_account_members m
				WHERE m.billing_account_id = ba.billing_account_id AND m.user_id = $1
			)
		ORDER BY ba.billing_account_id ASC
		FOR UPDATE`, userID)
	if err != nil {
		return nil, h.internal(ctx, "delete_account.lock_accounts", err)
	}
	lockedAccounts := make(map[string]struct{})
	for lockRows.Next() {
		var accountID string
		if err := lockRows.Scan(&accountID); err != nil {
			lockRows.Close()
			return nil, h.internal(ctx, "delete_account.lock_accounts_scan", err)
		}
		lockedAccounts[accountID] = struct{}{}
	}
	lockRows.Close()
	if err := lockRows.Err(); err != nil {
		return nil, h.internal(ctx, "delete_account.lock_accounts_err", err)
	}

	rows, err := tx.Query(ctx, `SELECT ba.billing_account_id::text, m.role
		FROM billing_account_members m
		JOIN billing_accounts ba ON ba.billing_account_id = m.billing_account_id
		WHERE m.user_id = $1 AND ba.delete_time IS NULL
		ORDER BY ba.billing_account_id ASC`, userID)
	if err != nil {
		return nil, h.internal(ctx, "delete_account.memberships", err)
	}
	hasOwnedBillingAccount := false
	hasUnlockedAccount := false
	for rows.Next() {
		var accountID, role string
		if err := rows.Scan(&accountID, &role); err != nil {
			rows.Close()
			return nil, h.internal(ctx, "delete_account.memberships_scan", err)
		}
		if role == "owner" {
			hasOwnedBillingAccount = true
		} else if _, ok := lockedAccounts[accountID]; !ok {
			hasUnlockedAccount = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, h.internal(ctx, "delete_account.memberships_err", err)
	}
	if hasOwnedBillingAccount {
		return nil, failedPrecondition("transfer ownership or delete all owned billing accounts before deleting your account")
	}
	if hasUnlockedAccount {
		return nil, unavailable("your billing account memberships changed while deleting your account; try again")
	}

	// Persist the durable deletion operation and commit before calling Logto so
	// a crash, request cancellation or later database failure after Logto
	// deletes the user can still finish local cleanup via the background worker
	// without requiring the deleted user to authenticate again.
	if !deletionRecorded {
		if _, err := tx.Exec(ctx, `INSERT INTO account_deletions (user_id, request_time)
			VALUES ($1, $2)`, userID, h.timestamp()); err != nil {
			return nil, h.internal(ctx, "delete_account.persist", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, h.internal(ctx, "delete_account.commit_persist", err)
	}

	// Delete the Logto identity outside the database transaction. Logto treats
	// 404 as deleted, making retries and worker reconciliation idempotent.
	if deleter, ok := h.directory.(directory.UserDeleter); ok {
		if err := deleter.DeleteUser(ctx, userID); err != nil {
			h.logger.WarnContext(ctx, "account_logto_delete_failed",
				slog.String("user_id", userID),
				slog.Any("error", err))
			return nil, unavailable("could not delete your Delino identity right now; try again in a moment")
		}
	}

	// Complete local cleanup under a bounded non-cancellable context so a
	// client disconnect right after Logto deletion still finishes immediately.
	// If this step fails or the process stops, the worker reconciles the
	// pending account_deletions row.
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := h.billing.CompleteAccountDeletion(settleCtx, userID); err != nil {
		return nil, h.internal(ctx, "delete_account.complete", err)
	}
	return connect.NewResponse(&accountsv1.DeleteAccountResponse{}), nil
}

func boolString(v bool) string {
	if v {
		return "true"
	}
	return "false"
}
