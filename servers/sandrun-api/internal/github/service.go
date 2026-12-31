// SPDX-License-Identifier: FSL-1.1-ALv2

package github

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/authz"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
)

// Handler serves GitHubService.
type Handler struct{ l *Layer }

var _ sandrunv1connect.GitHubServiceHandler = (*Handler)(nil)

// Input bounds of LinkGitHubInstallation. GitHub OAuth codes are 20
// characters today; the bound leaves room without accepting large values.
const (
	maxCodeLength  = 512
	maxStateLength = 128
)

func hashState(state string) []byte {
	h := sha256.Sum256([]byte(state))
	return h[:]
}

// gitHubUnavailable maps a GitHub call error of an RPC.
func (l *Layer) gitHubUnavailable(ctx context.Context, op string) error {
	// The GitHub HTTP client can time out while the RPC context is still active.
	if err := ctx.Err(); err != nil {
		return l.svc.Internal(ctx, op, err)
	}
	return api.ErrUnavailable("GitHub is unavailable or refused the call; try again")
}

// CreateGitHubInstallUrl returns the installation URL of the app with a new
// single-use state that binds the organization and the caller and expires
// after 10 minutes. Only the SHA-256 hash of the state is stored.
func (h *Handler) CreateGitHubInstallUrl(ctx context.Context, req *connect.Request[sandrunv1.CreateGitHubInstallUrlRequest]) (*connect.Response[sandrunv1.CreateGitHubInstallUrlResponse], error) {
	l := h.l
	s := l.svc
	c, err := s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionManageIntegrations)
	if err != nil {
		return nil, err
	}
	if !l.Configured() {
		return nil, errNotConfigured
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, s.Internal(ctx, "create install state", err)
	}
	state := base64.RawURLEncoding.EncodeToString(raw)
	expire := s.NowUTC().Add(installStateLifetime)
	if _, err := s.DB.Pool.Exec(ctx, "INSERT INTO github_install_states (state_hash, organization_id, user_id, expire_time) VALUES ($1, $2, $3, $4)",
		hashState(state), c.OrganizationID, c.UserID, expire); err != nil {
		return nil, s.Internal(ctx, "store install state", err)
	}
	return connect.NewResponse(&sandrunv1.CreateGitHubInstallUrlResponse{Url: l.gh.InstallURL(state), ExpireTime: prototime.Timestamp(expire)}), nil
}

// LinkGitHubInstallation consumes the state, exchanges the code for a
// GitHub user access token, checks with GET /user/installations that the
// user can access the configured app's installation on an organization
// account, checks that the user administers that organization, and selects
// the Default runner group. It checks the current app installation state
// before storing the link. The user access token is discarded after the
// authorization checks.
func (h *Handler) LinkGitHubInstallation(ctx context.Context, req *connect.Request[sandrunv1.LinkGitHubInstallationRequest]) (*connect.Response[sandrunv1.LinkGitHubInstallationResponse], error) {
	l := h.l
	s := l.svc
	m := req.Msg
	c, err := s.Authorize(ctx, s.DB.Pool, m.GetOrganizationId(), authz.ActionManageIntegrations)
	if err != nil {
		return nil, err
	}
	if !l.Configured() {
		return nil, errNotConfigured
	}
	ghID := m.GetGithubInstallationId()
	switch {
	case ghID <= 0:
		return nil, api.ErrInvalidf("invalid github_installation_id: must be positive")
	case m.GetCode() == "" || len(m.GetCode()) > maxCodeLength:
		return nil, api.ErrInvalidf("invalid code: must be the code from the GitHub callback")
	case m.GetState() == "" || len(m.GetState()) > maxStateLength:
		return nil, api.ErrInvalidf("invalid state: must be the state from the GitHub callback")
	}
	// Count every attempt against the same per-user limit as OwnSand link validation.
	if ok, retry := s.Limits.PerUser.Allow("github-link:"+c.UserID, 1); !ok {
		return nil, api.ErrRateLimited(retry)
	}
	// The state is single-use: it is consumed before the GitHub calls, so a
	// failed link needs a new installation URL.
	stateHash := hashState(m.GetState())
	err = l.consumeInstallState(ctx, c, stateHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, l.installStateError(ctx, c, stateHash)
	}
	if err != nil {
		return nil, s.Internal(ctx, "consume install state", err)
	}
	token, err := l.gh.ExchangeCode(ctx, m.GetCode())
	if errors.Is(err, githubapi.ErrBadCode) {
		return nil, api.ErrInvalidf("invalid code: GitHub rejected it; start the installation again")
	}
	if err != nil {
		return nil, l.gitHubUnavailable(ctx, "exchange oauth code")
	}
	list, err := l.gh.UserInstallations(ctx, token)
	if err != nil {
		return nil, l.gitHubUnavailable(ctx, "list user installations")
	}
	var found *githubapi.Installation
	for i := range list {
		if list[i].ID == ghID {
			found = &list[i]
		}
	}
	if found == nil || found.AppID != l.gh.AppID() {
		return nil, api.ErrPermission("the GitHub user cannot access this installation of the SandRun GitHub App")
	}
	// The numeric account ID identifies the organization across login changes.
	// A link without it could never check that the installation still belongs
	// to the linked account, so a response that omits it establishes no link.
	if found.Account.ID <= 0 {
		s.Logger.WarnContext(ctx, "github_installation_account_id_missing", slog.String("organization_id", c.OrganizationID),
			slog.Int64("github_installation_id", ghID))
		return nil, l.gitHubUnavailable(ctx, "list user installations")
	}
	if !found.IsOrganization() {
		return nil, api.ErrPrecondition("the installation is on a personal account; SandRun registers only organization runners, so install the app on a GitHub organization")
	}
	if found.SuspendedAt != nil {
		return nil, api.ErrPrecondition("the installation is suspended in GitHub; unsuspend it first")
	}
	// GitHub also lists an installation for a user who has only read access to
	// it, so visibility does not show authority over the organization.
	if err := l.checkOrganizationAdmin(ctx, c, token, ghID, found.Account.Login); err != nil {
		return nil, err
	}
	groups, err := l.gh.RunnerGroups(ctx, ghID, found.Account.Login)
	if err != nil {
		return nil, l.gitHubUnavailable(ctx, "list runner groups")
	}
	var group *githubapi.RunnerGroup
	for i := range groups {
		if groups[i].Default || (group == nil && groups[i].Name == "Default") {
			group = &groups[i]
		}
	}
	if group == nil {
		return nil, api.ErrPrecondition("the GitHub organization has no Default runner group")
	}
	if err := s.RecheckDirectoryMembership(ctx, c, authz.ActionManageIntegrations); err != nil {
		return nil, err
	}
	var out *Installation
	err = db.InTxWithContexts(ctx, ctx, func(ctx context.Context) (pgx.Tx, error) {
		return s.DB.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock_shared("+installationLifecycleKey+")", ghID); err != nil {
			return err
		}
		if err := api.LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
			return err
		}
		if err := s.RecheckMembershipLocked(ctx, tx, c, authz.ActionManageIntegrations); err != nil {
			return err
		}
		existing, err := l.byGitHubID(ctx, tx, ghID, lockUpdate)
		if err != nil {
			return err
		}
		if existing != nil {
			return installationLinkConflict(existing, c.OrganizationID)
		}
		// GitHub may have suspended or deleted the installation after the
		// user lookup, and a delivery may have found no link to update.
		lookupCtx, cancel := context.WithTimeout(ctx, installationStateTimeout)
		current, err := l.gh.InstallationState(lookupCtx, ghID)
		cancel()
		if githubapi.IsNotFound(err) {
			return api.ErrPrecondition("the installation is no longer present in GitHub")
		}
		if err != nil {
			return l.gitHubUnavailable(ctx, "get installation state")
		}
		if current.Suspended {
			return api.ErrPrecondition("the installation is suspended in GitHub; unsuspend it first")
		}
		// The administrator check named the organization by its login. After a
		// rename, that login can belong to another organization.
		if !strings.EqualFold(current.Login, found.Account.Login) {
			return api.ErrPrecondition("the GitHub organization was renamed during the link; start the installation again")
		}
		now := s.NowUTC()
		out, err = scanInstallation(tx.QueryRow(ctx, `INSERT INTO github_installations (installation_id, organization_id, github_installation_id, github_account_login,
			github_account_id, state, github_runner_group_id, runner_group_name, linked_by_user_id, create_time, update_time)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10)
			ON CONFLICT (github_installation_id) DO NOTHING RETURNING `+installationColumns,
			api.NewID(), c.OrganizationID, ghID, current.Login, found.Account.ID, int16(sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_ACTIVE),
			group.ID, group.Name, c.UserID, now))
		if errors.Is(err, pgx.ErrNoRows) {
			// The winning insert can commit after this INSERT takes its snapshot.
			// Read the owner in a separate statement with a fresh snapshot.
			existing, err := l.byGitHubID(ctx, tx, ghID, lockUpdate)
			if err != nil {
				return err
			}
			return installationLinkConflict(existing, c.OrganizationID)
		}
		if err != nil {
			return err
		}
		return s.WriteAudit(ctx, tx, api.AuditEvent{
			OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_GITHUB_INSTALLATION_LINKED, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_GITHUB_INSTALLATION, TargetID: out.ID,
		})
	})
	if err != nil {
		return nil, s.Internal(ctx, "link github installation", err)
	}
	s.Logger.InfoContext(ctx, "github_installation_linked", slog.String("organization_id", c.OrganizationID), slog.String("installation_id", out.ID),
		slog.Int64("github_installation_id", ghID), slog.Int64("github_runner_group_id", group.ID))
	s.WorkChanged(c.OrganizationID)
	return connect.NewResponse(&sandrunv1.LinkGitHubInstallationResponse{Installation: out.proto()}), nil
}

// checkOrganizationAdmin allows the link only when GitHub confirms that the
// user of the token has admin access to the organization.
func (l *Layer) checkOrganizationAdmin(ctx context.Context, caller api.Caller, userToken string, ghID int64, login string) error {
	err := l.gh.CheckOrganizationAdmin(ctx, userToken, login)
	if err == nil {
		return nil
	}
	// A rate limit can answer 403, and it says nothing about the user.
	status := githubapi.StatusOf(err)
	refused := (status == http.StatusForbidden || status == http.StatusNotFound) &&
		!githubapi.IsRateLimited(err) && !githubapi.IsUnclassifiedForbidden(err)
	if !refused {
		return l.gitHubUnavailable(ctx, "check organization admin")
	}
	l.svc.Logger.WarnContext(ctx, "github_installation_link_refused", slog.String("organization_id", caller.OrganizationID),
		slog.String("user_id", caller.UserID), slog.Int64("github_installation_id", ghID), slog.Int("status", status))
	return api.ErrPermission("the GitHub user does not have admin access to the GitHub organization of this installation")
}

func (l *Layer) consumeInstallState(ctx context.Context, caller api.Caller, stateHash []byte) error {
	s := l.svc
	return s.DB.InTx(ctx, func(tx pgx.Tx) error {
		var expireTime time.Time
		if err := tx.QueryRow(ctx, `SELECT expire_time FROM github_install_states
			WHERE state_hash = $1 AND organization_id = $2 AND user_id = $3 FOR UPDATE`,
			stateHash, caller.OrganizationID, caller.UserID).Scan(&expireTime); err != nil {
			return err
		}
		// Sample the clock after PostgreSQL grants the row lock.
		if !s.NowUTC().Before(expireTime) {
			return pgx.ErrNoRows
		}
		_, err := tx.Exec(ctx, "DELETE FROM github_install_states WHERE state_hash = $1", stateHash)
		return err
	})
}

func installationLinkConflict(existing *Installation, organizationID string) error {
	switch {
	case existing == nil:
		return api.ErrAlreadyExists("the installation was linked by a concurrent request; start the installation again")
	case existing.OrganizationID == organizationID:
		return api.ErrAlreadyExists("the installation is already linked to this organization")
	default:
		return api.ErrAlreadyExists("the installation is linked to another SandRun organization")
	}
}

// installStateError checks live state and issuer membership in one snapshot.
func (l *Layer) installStateError(ctx context.Context, caller api.Caller, stateHash []byte) error {
	invalid := connect.NewError(connect.CodeInvalidArgument, errors.New("invalid state: unknown, expired, already used or created by another user or organization; start the installation again"))
	if !caller.Principal.IsUser() {
		return invalid
	}

	var role int16
	err := l.svc.DB.Pool.QueryRow(ctx, `SELECT m.role
		FROM github_install_states AS s
		JOIN memberships AS m ON m.organization_id = s.organization_id AND m.user_id = s.user_id
		WHERE s.state_hash = $1 AND s.organization_id <> $2 AND s.user_id = $3 AND s.expire_time > $4`,
		stateHash, caller.OrganizationID, caller.UserID, l.svc.NowUTC()).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return invalid
	}
	if err != nil {
		return l.svc.Internal(ctx, "check install state organization", err)
	}
	if authz.RoleAllowed(sandrunv1.Role(role), authz.ActionManageIntegrations) {
		detail, err := connect.NewErrorDetail(&sandrunv1.GitHubInstallOrganizationMismatch{})
		if err != nil {
			return l.svc.Internal(ctx, "encode install state mismatch", err)
		}
		invalid.AddDetail(detail)
	}
	return invalid
}

// ListGitHubInstallations lists the links of the organization. It reads
// only stored state, so it also works without a GitHub App configuration.
func (h *Handler) ListGitHubInstallations(ctx context.Context, req *connect.Request[sandrunv1.ListGitHubInstallationsRequest]) (*connect.Response[sandrunv1.ListGitHubInstallationsResponse], error) {
	s := h.l.svc
	m := req.Msg
	c, err := s.Authorize(ctx, s.DB.Pool, m.GetOrganizationId(), authz.ActionRead)
	if err != nil {
		return nil, err
	}
	limit, after, err := api.PageArgs(m.GetPageSize(), m.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Pool.Query(ctx, "SELECT "+installationColumns+" FROM github_installations WHERE organization_id = $1 AND installation_id > $2 ORDER BY installation_id LIMIT $3",
		c.OrganizationID, api.AfterKey(after), limit)
	if err != nil {
		return nil, s.Internal(ctx, "list github installations", err)
	}
	defer rows.Close()
	resp := &sandrunv1.ListGitHubInstallationsResponse{}
	last := ""
	for rows.Next() {
		i, err := scanInstallation(rows)
		if err != nil {
			return nil, s.Internal(ctx, "list github installations", err)
		}
		resp.Installations = append(resp.Installations, i.proto())
		last = i.ID
	}
	if err := rows.Err(); err != nil {
		return nil, s.Internal(ctx, "list github installations", err)
	}
	resp.NextPageToken = api.NextPageToken(len(resp.Installations), limit, last)
	return connect.NewResponse(resp), nil
}

// activeInstallation authorizes a call on one installation that needs
// GitHub and loads the installation, which must be ACTIVE.
func (l *Layer) activeInstallation(ctx context.Context, orgID, installationID string) (api.Caller, *Installation, error) {
	s := l.svc
	c, err := s.Authorize(ctx, s.DB.Pool, orgID, authz.ActionManageIntegrations)
	if err != nil {
		return c, nil, err
	}
	id, err := api.NormalizeID("installation_id", installationID)
	if err != nil {
		return c, nil, err
	}
	if !l.Configured() {
		return c, nil, errNotConfigured
	}
	inst, err := l.installation(ctx, s.DB.Pool, c.OrganizationID, id, lockNone)
	if err != nil {
		return c, nil, s.Internal(ctx, "get github installation", err)
	}
	if !inst.Active() {
		return c, nil, api.ErrPrecondition("the installation is not active in GitHub")
	}
	return c, inst, nil
}

func groupProto(g githubapi.RunnerGroup) *sandrunv1.GitHubRunnerGroup {
	return &sandrunv1.GitHubRunnerGroup{GithubRunnerGroupId: g.ID, Name: g.Name, Visibility: g.Visibility, IsDefault: g.Default}
}

// ListGitHubRunnerGroups lists the runner groups of the installation's
// organization. It calls GitHub, so it needs the role of the installation
// management (recorded decision).
func (h *Handler) ListGitHubRunnerGroups(ctx context.Context, req *connect.Request[sandrunv1.ListGitHubRunnerGroupsRequest]) (*connect.Response[sandrunv1.ListGitHubRunnerGroupsResponse], error) {
	l := h.l
	_, inst, err := l.activeInstallation(ctx, req.Msg.GetOrganizationId(), req.Msg.GetInstallationId())
	if err != nil {
		return nil, err
	}
	groups, err := l.gh.RunnerGroups(ctx, inst.GitHubID, inst.Login)
	if err != nil {
		return nil, l.gitHubUnavailable(ctx, "list runner groups")
	}
	resp := &sandrunv1.ListGitHubRunnerGroupsResponse{}
	for _, g := range groups {
		resp.RunnerGroups = append(resp.RunnerGroups, groupProto(g))
	}
	return connect.NewResponse(resp), nil
}

// UpdateGitHubInstallation sets the runner group of an installation after
// it checks with GitHub that the group exists. Runners that start after the
// change register in the new group.
func (h *Handler) UpdateGitHubInstallation(ctx context.Context, req *connect.Request[sandrunv1.UpdateGitHubInstallationRequest]) (*connect.Response[sandrunv1.UpdateGitHubInstallationResponse], error) {
	l := h.l
	s := l.svc
	c, inst, err := l.activeInstallation(ctx, req.Msg.GetOrganizationId(), req.Msg.GetInstallationId())
	if err != nil {
		return nil, err
	}
	groupID := req.Msg.GetGithubRunnerGroupId()
	if groupID <= 0 {
		return nil, api.ErrInvalidf("invalid github_runner_group_id: must be positive")
	}
	groups, err := l.gh.RunnerGroups(ctx, inst.GitHubID, inst.Login)
	if err != nil {
		return nil, l.gitHubUnavailable(ctx, "list runner groups")
	}
	var group *githubapi.RunnerGroup
	for i := range groups {
		if groups[i].ID == groupID {
			group = &groups[i]
		}
	}
	if group == nil {
		return nil, api.ErrInvalidf("invalid github_runner_group_id: the GitHub organization has no such runner group")
	}
	if err := s.RecheckDirectoryMembership(ctx, c, authz.ActionManageIntegrations); err != nil {
		return nil, err
	}
	var out *Installation
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := api.LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
			return err
		}
		if err := s.RecheckMembershipLocked(ctx, tx, c, authz.ActionManageIntegrations); err != nil {
			return err
		}
		// A lifecycle event or unlink can commit while GitHub lists the groups.
		current, err := l.installation(ctx, tx, c.OrganizationID, inst.ID, lockUpdate)
		if err != nil {
			return err
		}
		if !current.Active() {
			return api.ErrPrecondition("the installation is not active in GitHub")
		}
		out, err = scanInstallation(tx.QueryRow(ctx, `UPDATE github_installations SET github_runner_group_id = $3, runner_group_name = $4, update_time = $5
			WHERE organization_id = $1 AND installation_id = $2 RETURNING `+installationColumns, c.OrganizationID, inst.ID, group.ID, group.Name, s.NowUTC()))
		if errors.Is(err, pgx.ErrNoRows) {
			return api.ErrNotFound("GitHub installation")
		}
		if err != nil {
			return err
		}
		return s.WriteAudit(ctx, tx, api.AuditEvent{
			OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_GITHUB_INSTALLATION_UPDATED, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_GITHUB_INSTALLATION, TargetID: inst.ID,
		})
	})
	if err != nil {
		return nil, s.Internal(ctx, "update github installation", err)
	}
	s.Logger.InfoContext(ctx, "github_installation_updated", slog.String("organization_id", c.OrganizationID), slog.String("installation_id", inst.ID),
		slog.Int64("github_runner_group_id", group.ID))
	return connect.NewResponse(&sandrunv1.UpdateGitHubInstallationResponse{Installation: out.proto()}), nil
}

// UnlinkGitHubInstallation removes the GitHub registrations of idle runners
// while holding the installation lock. Each confirmed removal commits with
// the runner's retirement. A final transaction deletes the link, ends open
// requests and retires the remaining idle runners. A runner whose removal
// GitHub refused stays so it can finish its job.
func (h *Handler) UnlinkGitHubInstallation(ctx context.Context, req *connect.Request[sandrunv1.UnlinkGitHubInstallationRequest]) (*connect.Response[sandrunv1.UnlinkGitHubInstallationResponse], error) {
	l := h.l
	s := l.svc
	c, err := s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionManageIntegrations)
	if err != nil {
		return nil, err
	}
	id, err := api.NormalizeID("installation_id", req.Msg.GetInstallationId())
	if err != nil {
		return nil, err
	}
	inst, err := l.installation(ctx, s.DB.Pool, c.OrganizationID, id, lockNone)
	if err != nil {
		return nil, s.Internal(ctx, "get github installation", err)
	}
	if err := s.RecheckDirectoryMembership(ctx, c, authz.ActionManageIntegrations); err != nil {
		return nil, err
	}
	var retired, deleted []string
	var released bool
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := api.LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
			return err
		}
		if err := s.RecheckMembershipLocked(ctx, tx, c, authz.ActionManageIntegrations); err != nil {
			return err
		}
		cur, err := l.byGitHubID(ctx, tx, inst.GitHubID, lockUpdate)
		if err != nil {
			return err
		}
		if cur == nil || cur.ID != inst.ID {
			return api.ErrNotFound("GitHub installation")
		}
		var skip map[string]bool
		if l.Configured() && cur.Active() {
			var out unlinkRetirement
			out, err = l.retireUnlinkRunners(ctx, tx, cur)
			retired, skip, released = out.retired, out.skip, out.released
			if err != nil {
				return err
			}
		}
		if deleted, err = l.deactivateTx(ctx, tx, cur, skip); err != nil {
			return err
		}
		// The exclusive installation lock puts this update after any JIT
		// attempt. Only rows that still prove no attempt can release here.
		if _, err := tx.Exec(ctx, `UPDATE github_runners SET registration_removed = true
			WHERE organization_id = $1 AND github_installation_id = $2
			  AND github_runner_id IS NULL AND jit_not_attempted AND NOT registration_removed`, cur.OrganizationID, cur.GitHubID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM github_installations WHERE installation_id = $1", inst.ID); err != nil {
			return err
		}
		return s.WriteAudit(ctx, tx, api.AuditEvent{
			OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_GITHUB_INSTALLATION_UNLINKED, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_GITHUB_INSTALLATION, TargetID: inst.ID,
		})
	})
	if err == nil {
		retired = append(retired, deleted...)
	}
	for _, id := range retired {
		l.engine.DeleteSandboxOf(context.WithoutCancel(ctx), c.OrganizationID, id)
	}
	// A committed removal marker frees pool capacity even when the runner
	// could not be retired.
	if err == nil || len(retired) > 0 || released {
		s.WorkChanged(c.OrganizationID)
	}
	if err != nil {
		return nil, s.Internal(ctx, "unlink github installation", err)
	}
	s.Logger.InfoContext(ctx, "github_installation_unlinked", slog.String("organization_id", c.OrganizationID), slog.String("installation_id", inst.ID),
		slog.Int64("github_installation_id", inst.GitHubID), slog.Int("runners_deleted", len(retired)))
	return connect.NewResponse(&sandrunv1.UnlinkGitHubInstallationResponse{}), nil
}
