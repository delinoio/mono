// SPDX-License-Identifier: FSL-1.1-ALv2

// Package profile implements RunnerProfileService: the validation and
// storage of runner profiles. The owning contract is the Runner profiles
// section of docs/servers-sandrun-api-foundation.md. The work layer reads
// profiles with Profiles.Get and List and registers a deletion hook that ends
// the profile's queued requests and deletes its idle runners.
package profile

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/ownsand/validate"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/authz"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/integration"
	"github.com/delinoio/mono/servers/sandrun-api/internal/link"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

// Resources are the sandbox resources of a profile.
type Resources struct {
	VCPUCount int32
	MemoryMiB int64
	DiskGiB   int64
}

// Profile is a stored runner profile.
type Profile struct {
	ID                 string
	OrganizationID     string
	Name               string
	Kind               sandrunv1.WorkloadKind
	AgentIntegrationID string
	WorkspacePath      string
	GuestOS            sandrunv1.GuestOs
	// Exactly one of BaseImage (a guest OS) and TemplateID is set.
	BaseImage   sandrunv1.GuestOs
	TemplateID  string
	Resources   Resources
	NetworkMode sandrunv1.NetworkMode
	IdleTTL     time.Duration
	// MaxTTL is zero when the sandboxes of the profile have no maximum
	// lifetime. Only a DEV_SESSION profile can omit it.
	MaxTTL       time.Duration
	Priority     sandrunv1.Priority
	MaxQueueWait time.Duration
	WarmCount    int32
	CreateTime   time.Time
	UpdateTime   time.Time
	WarmRevision string // Changes with every profile update.
}

// GitHubLabel is the `runs-on` label of a GITHUB_JOB profile.
func (p *Profile) GitHubLabel() string {
	if p.Kind != sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB {
		return ""
	}
	return "sandrun-" + p.Name
}

// Proto returns the API form.
func (p *Profile) Proto() *sandrunv1.RunnerProfile {
	out := &sandrunv1.RunnerProfile{
		RunnerProfileId: p.ID, OrganizationId: p.OrganizationID, Name: p.Name, WorkloadKind: p.Kind,
		AgentIntegrationId: p.AgentIntegrationID, WorkspacePath: p.WorkspacePath, GuestOs: p.GuestOS,
		Resources:   &sandrunv1.Resources{VcpuCount: p.Resources.VCPUCount, MemoryMib: p.Resources.MemoryMiB, DiskGib: p.Resources.DiskGiB},
		NetworkMode: p.NetworkMode, IdleTtl: durationpb.New(p.IdleTTL), MaxTtl: p.maxTTLProto(), Priority: p.Priority,
		MaxQueueWait: durationpb.New(p.MaxQueueWait), WarmCount: p.WarmCount, GithubLabel: p.GitHubLabel(),
		CreateTime: api.Timestamp(p.CreateTime), UpdateTime: api.Timestamp(p.UpdateTime),
	}
	if p.TemplateID != "" {
		out.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: p.TemplateID}
	} else {
		out.Source = &sandrunv1.RunnerProfile_BaseImage{BaseImage: p.BaseImage}
	}
	return out
}

// maxTTLProto is the API and OwnSand form of MaxTTL: nil without a maximum
// lifetime.
func (p *Profile) maxTTLProto() *durationpb.Duration {
	if p.MaxTTL == 0 {
		return nil
	}
	return durationpb.New(p.MaxTTL)
}

// OwnSandBaseImage returns the OwnSand base image of a base image source.
func OwnSandBaseImage(g sandrunv1.GuestOs) ownsandv1.BaseImage {
	switch g {
	case sandrunv1.GuestOs_GUEST_OS_LINUX:
		return ownsandv1.BaseImage_BASE_IMAGE_LINUX
	case sandrunv1.GuestOs_GUEST_OS_MACOS:
		return ownsandv1.BaseImage_BASE_IMAGE_MACOS
	case sandrunv1.GuestOs_GUEST_OS_WINDOWS:
		return ownsandv1.BaseImage_BASE_IMAGE_WINDOWS
	}
	return ownsandv1.BaseImage_BASE_IMAGE_UNSPECIFIED
}

// OwnSandGuestOS converts a guest OS.
func OwnSandGuestOS(g sandrunv1.GuestOs) ownsandv1.GuestOs { return ownsandv1.GuestOs(g) }

// DeletionHook lets the work layer clean up when DeleteRunnerProfile runs.
// Claim runs first, in a transaction that holds the rechecked membership of the
// caller and the profile lock, so a denied deletion ends no work. It ends the
// warm runners and the runners that wait for work. Prepare runs after that
// commit and may call OwnSand, only for work that is already ended; its error
// keeps the profile. InTx runs with the profile locked in the transaction that
// deletes it. Claim and InTx can return best-effort work to run after their
// commit. Busy runners finish their work. The after-commit work runs under the
// request context: a hook detaches itself from cancellation only for the steps
// that must complete, and leaves the rest to its reconciler.
type DeletionHook struct {
	Name    string
	Claim   func(ctx context.Context, tx pgx.Tx, orgID, profileID string) (afterCommit func(context.Context), err error)
	Prepare func(ctx context.Context, orgID, profileID string) error
	InTx    func(ctx context.Context, tx pgx.Tx, orgID, profileID string) (afterCommit func(context.Context), err error)
}

// GitHubLabelClaim retires registrations before a GitHub profile claims a
// name. Check runs in the transaction after the unique profile name is written.
type GitHubLabelClaim struct {
	Prepare func(context.Context, *Profile) error
	Check   func(context.Context, pgx.Tx, *Profile) error
}

// Profiles stores runner profiles.
type Profiles struct {
	svc              *api.Service
	links            *link.Links
	integrations     *integration.Store
	rules            Rules
	hooks            []DeletionHook
	githubLabelClaim GitHubLabelClaim
}

// Register mounts RunnerProfileService with the validation rules.
func Register(r *app.Registry, links *link.Links, integrations *integration.Store, rules Rules) *Profiles {
	p := &Profiles{svc: r.Service, links: links, integrations: integrations, rules: rules}
	r.Handle(sandrunv1connect.NewRunnerProfileServiceHandler(&Handler{p: p}, r.HandlerOptions()...))
	return p
}

// OnDeletion registers a deletion hook.
func (ps *Profiles) OnDeletion(h DeletionHook) { ps.hooks = append(ps.hooks, h) }

// Rules returns the validation rules of the store. The work layers read
// the guest OS eligibility from them.
func (ps *Profiles) Rules() Rules { return ps.rules }

// Eligible reports whether a saved profile can route work and keep warm
// runners. A profile that an earlier release saved can fail the current
// rules (for example, a WINDOWS profile). Such a profile stays visible so
// an administrator can edit or delete it, but it never reaches OwnSand.
func (ps *Profiles) Eligible(p *Profile) bool { return ps.rules.GuestOSSupported(p.GuestOS) }

// IneligibleError returns the failed_precondition error that names why a
// saved profile cannot route work, or nil when the profile is eligible.
func (ps *Profiles) IneligibleError(p *Profile) error {
	if ps.Eligible(p) {
		return nil
	}
	return api.ErrPrecondition("runner profile " + p.Name + " cannot start runners: " + windowsGuestUnsupported +
		". Edit the profile to use LINUX or MACOS with a matching source, delete it, or choose another profile.")
}

// OnGitHubLabelClaim registers the GitHub layer's name claim checks.
func (ps *Profiles) OnGitHubLabelClaim(h GitHubLabelClaim) { ps.githubLabelClaim = h }

func (ps *Profiles) prepareGitHubLabelClaim(ctx context.Context, p *Profile, claim bool) error {
	if claim && ps.githubLabelClaim.Prepare != nil {
		return ps.githubLabelClaim.Prepare(ctx, p)
	}
	return nil
}

func (ps *Profiles) checkGitHubLabelClaim(ctx context.Context, tx pgx.Tx, p *Profile, claim bool) error {
	if claim && ps.githubLabelClaim.Check != nil {
		return ps.githubLabelClaim.Check(ctx, tx, p)
	}
	return nil
}

// noMaxTTLPlaceholder is what max_ttl_ms holds for a profile without a maximum
// lifetime (no_max_ttl). The previous release reads max_ttl_ms, but not
// no_max_ttl, and starts sandboxes with this valid lifetime. When it writes
// another max_ttl_ms, that value is the lifetime of the profile, although
// no_max_ttl stays true. Remove the placeholder when max_ttl_ms becomes
// nullable; see migration 00034_dev_session_pause_and_unlimited_ttl.sql.
const noMaxTTLPlaceholder = validate.MaxTTL

// storedMaxTTL returns the max_ttl_ms and no_max_ttl column values.
func (p *Profile) storedMaxTTL() (int64, bool) {
	if p.MaxTTL == 0 {
		return noMaxTTLPlaceholder.Milliseconds(), true
	}
	return p.MaxTTL.Milliseconds(), false
}

const profileColumns = `runner_profile_id::text, organization_id::text, name, workload_kind, COALESCE(agent_integration_id::text, ''), workspace_path,
	guest_os, COALESCE(base_image, 0), COALESCE(ownsand_template_id::text, ''), vcpu_count, memory_mib, disk_gib, network_mode,
	idle_ttl_ms, max_ttl_ms, priority, max_queue_wait_ms, warm_count, create_time, update_time, warm_revision::text, no_max_ttl`

// Scan reads a row of profileColumns.
func Scan(row pgx.Row) (*Profile, error) {
	var p Profile
	var kind, guest, base, network, priority int16
	var idle, maxTTL, wait int64
	var noMaxTTL bool
	if err := row.Scan(&p.ID, &p.OrganizationID, &p.Name, &kind, &p.AgentIntegrationID, &p.WorkspacePath, &guest, &base, &p.TemplateID,
		&p.Resources.VCPUCount, &p.Resources.MemoryMiB, &p.Resources.DiskGiB, &network, &idle, &maxTTL, &priority, &wait, &p.WarmCount,
		&p.CreateTime, &p.UpdateTime, &p.WarmRevision, &noMaxTTL); err != nil {
		return nil, err
	}
	p.Kind, p.GuestOS, p.BaseImage = sandrunv1.WorkloadKind(kind), sandrunv1.GuestOs(guest), sandrunv1.GuestOs(base)
	p.NetworkMode, p.Priority = sandrunv1.NetworkMode(network), sandrunv1.Priority(priority)
	p.IdleTTL, p.MaxTTL, p.MaxQueueWait = time.Duration(idle)*time.Millisecond, time.Duration(maxTTL)*time.Millisecond, time.Duration(wait)*time.Millisecond
	if noMaxTTL && p.MaxTTL == noMaxTTLPlaceholder {
		p.MaxTTL = 0
	}
	return &p, nil
}

// Columns is the column list that Scan reads, for joins of later layers.
const Columns = profileColumns

// Get loads a profile of the organization (not_found otherwise).
func (ps *Profiles) Get(ctx context.Context, q db.Querier, orgID, id string) (*Profile, error) {
	p, err := Scan(q.QueryRow(ctx, "SELECT "+profileColumns+" FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2", orgID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, api.ErrNotFound("runner profile")
	}
	return p, err
}

// LockShare holds a shared profile row lock until the transaction ends.
// The caller must lock the organization first, as DeleteRunnerProfile does.
// Deletion either finds the committed work or removes the profile before
// the caller can create it.
func LockShare(ctx context.Context, tx pgx.Tx, orgID, id string) error {
	var locked int
	err := tx.QueryRow(ctx, "SELECT 1 FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2 FOR SHARE", orgID, id).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.ErrNotFound("runner profile")
	}
	return err
}

// LockShareRevision locks the profile through the end of the transaction
// if its revision matches. The caller must lock the organization first.
func LockShareRevision(ctx context.Context, tx pgx.Tx, orgID, id, revision string) (bool, error) {
	var locked int
	err := tx.QueryRow(ctx, `SELECT 1 FROM runner_profiles WHERE organization_id = $1
		AND runner_profile_id = $2 AND warm_revision = $3 FOR SHARE`, orgID, id, revision).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// ListAll returns every profile of the organization.
func (ps *Profiles) ListAll(ctx context.Context, q db.Querier, orgID string) ([]*Profile, error) {
	rows, err := q.Query(ctx, "SELECT "+profileColumns+" FROM runner_profiles WHERE organization_id = $1 ORDER BY runner_profile_id", orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Profile, error) {
		return Scan(row)
	})
}

func durationField(field string, d interface {
	CheckValid() error
	AsDuration() time.Duration
}) (time.Duration, error) {
	if d == nil {
		return 0, nil
	}
	if err := d.CheckValid(); err != nil {
		return 0, api.ErrInvalidf("invalid %s: %v", field, err)
	}
	// The durations are stored in milliseconds, so a value with a smaller
	// part would read back as another value.
	if d.AsDuration()%time.Millisecond != 0 {
		return 0, api.ErrInvalidf("invalid %s: must be a whole number of milliseconds", field)
	}
	return d.AsDuration(), nil
}

// applyField copies the field of in that a mask path names into p.
func applyField(p *Profile, in *sandrunv1.RunnerProfile, path string) error {
	var err error
	switch path {
	case "name":
		p.Name = in.GetName()
	case "workspace_path":
		p.WorkspacePath = in.GetWorkspacePath()
	case "guest_os":
		p.GuestOS = in.GetGuestOs()
	case "source":
		p.BaseImage, p.TemplateID = sandrunv1.GuestOs_GUEST_OS_UNSPECIFIED, ""
		switch s := in.GetSource().(type) {
		case *sandrunv1.RunnerProfile_BaseImage:
			p.BaseImage = s.BaseImage
		case *sandrunv1.RunnerProfile_OwnsandTemplateId:
			p.TemplateID = s.OwnsandTemplateId
		}
	case "resources":
		r := in.GetResources()
		p.Resources = Resources{VCPUCount: r.GetVcpuCount(), MemoryMiB: r.GetMemoryMib(), DiskGiB: r.GetDiskGib()}
	case "resources.vcpu_count":
		p.Resources.VCPUCount = in.GetResources().GetVcpuCount()
	case "resources.memory_mib":
		p.Resources.MemoryMiB = in.GetResources().GetMemoryMib()
	case "resources.disk_gib":
		p.Resources.DiskGiB = in.GetResources().GetDiskGib()
	case "network_mode":
		p.NetworkMode = in.GetNetworkMode()
	case "idle_ttl":
		if in.GetIdleTtl() == nil {
			return api.ErrInvalidf("invalid idle_ttl: is required")
		}
		p.IdleTTL, err = durationField("idle_ttl", in.GetIdleTtl())
	case "max_ttl":
		if in.GetMaxTtl() == nil {
			if p.Kind != sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION {
				return api.ErrInvalidf("invalid max_ttl: is required")
			}
			p.MaxTTL = 0
			return nil
		}
		p.MaxTTL, err = durationField("max_ttl", in.GetMaxTtl())
		if err == nil && p.MaxTTL <= 0 {
			// Zero is the stored form of an absent max_ttl.
			return api.ErrInvalidf("invalid max_ttl: must be greater than zero")
		}
	case "priority":
		p.Priority = in.GetPriority()
	case "max_queue_wait":
		p.MaxQueueWait, err = durationField("max_queue_wait", in.GetMaxQueueWait())
	case "warm_count":
		p.WarmCount = in.GetWarmCount()
	case "workload_kind", "agent_integration_id":
		return api.ErrInvalidf("invalid update_mask: %s cannot change after creation", path)
	default:
		return api.ErrInvalidf("invalid update_mask: unknown path %q", path)
	}
	return err
}

// applyUpdateMask treats the source paths as a set and replaces the source once.
func applyUpdateMask(p *Profile, in *sandrunv1.RunnerProfile, paths []string) error {
	var source, baseImage, templateID bool
	for _, path := range paths {
		switch path {
		case "source":
			source = true
		case "base_image":
			baseImage = true
		case "ownsand_template_id":
			templateID = true
		default:
			if err := applyField(p, in, path); err != nil {
				return err
			}
		}
	}
	if baseImage || templateID {
		_, hasBaseImage := in.GetSource().(*sandrunv1.RunnerProfile_BaseImage)
		_, hasTemplateID := in.GetSource().(*sandrunv1.RunnerProfile_OwnsandTemplateId)
		if !(baseImage && hasBaseImage || templateID && hasTemplateID) {
			return api.ErrInvalidf("invalid update_mask: source must select a named oneof member")
		}
	}
	if source || baseImage || templateID {
		return applyField(p, in, "source")
	}
	return nil
}

var settablePaths = []string{"name", "workspace_path", "guest_os", "source", "resources", "network_mode", "idle_ttl", "max_ttl", "priority", "max_queue_wait", "warm_count"}

// vendorOf returns the vendor of the profile's integration.
func (ps *Profiles) vendorOf(ctx context.Context, q db.Querier, p *Profile) (sandrunv1.AgentVendor, error) {
	if p.Kind != sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION || p.AgentIntegrationID == "" {
		return sandrunv1.AgentVendor_AGENT_VENDOR_UNSPECIFIED, nil
	}
	id, err := api.NormalizeID("agent_integration_id", p.AgentIntegrationID)
	if err != nil {
		return 0, err
	}
	p.AgentIntegrationID = id
	in, err := ps.integrations.Get(ctx, q, p.OrganizationID, id)
	if err != nil {
		return 0, err
	}
	return in.Vendor, nil
}

// checkTemplate checks the guest OS of a template source with OwnSand when
// the organization has an ACTIVE link. The dispatcher checks the template
// again with the active link before provisioning a runner.
func (ps *Profiles) checkTemplate(ctx context.Context, p *Profile) error {
	if p.TemplateID == "" {
		return nil
	}
	client, _, err := ps.links.Client(ctx, p.OrganizationID)
	if err != nil {
		if connect.CodeOf(err) == connect.CodeFailedPrecondition {
			return nil
		}
		return err
	}
	guest, err := client.TemplateGuestOS(ctx, p.TemplateID)
	if err != nil {
		// A caller context that has ended makes the SDK answer with a
		// Connect deadline_exceeded or canceled code. That is not an OwnSand
		// outage, so return the context error and let Service.Internal map
		// it to the caller's own deadline_exceeded or canceled status. A
		// provider deadline with a live caller context still maps to
		// unavailable below.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("check template: %w", ctxErr)
		}
		var ce *connect.Error
		if errors.Is(err, context.Canceled) || !errors.As(err, &ce) {
			return fmt.Errorf("check template: %w", err)
		}
		// Only a confirmed absence proves that the template does not exist.
		// A not_found that the client made from the plain HTTP 404 of an
		// intermediary leaves the template state unknown, so it takes the
		// default branch below, like the dispatcher treats it.
		if ownsandclient.TemplateConfirmedMissing(err) {
			return api.ErrInvalidf("invalid source.ownsand_template_id: the linked OwnSand organization has no such template")
		}
		switch ce.Code() {
		case connect.CodeUnavailable, connect.CodeDeadlineExceeded:
			return api.ErrUnavailable("OwnSand is unavailable; try again")
		case connect.CodeUnauthenticated, connect.CodePermissionDenied:
			return api.ErrPrecondition("OwnSand rejected the organization's OwnSand API key")
		case connect.CodeResourceExhausted:
			return connect.NewError(connect.CodeResourceExhausted, errors.New("OwnSand: "+ce.Message()))
		default:
			// Service.Internal passes through wrapped Connect errors.
			return fmt.Errorf("check template: OwnSand answered %s: %s", ce.Code(), ce.Message())
		}
	}
	if guest != OwnSandGuestOS(p.GuestOS) {
		return api.ErrInvalidf("invalid source.ownsand_template_id: the template's guest OS is not guest_os")
	}
	return nil
}

func (ps *Profiles) changed(ctx context.Context, orgID string) {
	ps.svc.WorkChanged(orgID)
}

// Handler serves RunnerProfileService.
type Handler struct{ p *Profiles }

var _ sandrunv1connect.RunnerProfileServiceHandler = (*Handler)(nil)

func (h *Handler) CreateRunnerProfile(ctx context.Context, req *connect.Request[sandrunv1.CreateRunnerProfileRequest]) (*connect.Response[sandrunv1.CreateRunnerProfileResponse], error) {
	ps := h.p
	s := ps.svc
	c, err := s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionManageRunnerProfiles)
	if err != nil {
		return nil, err
	}
	in := req.Msg.GetProfile()
	if in == nil {
		return nil, api.ErrInvalidf("invalid profile: is required")
	}
	// Reject an unsupported guest OS before any field or integration check, so
	// the caller sees the guest OS guidance first.
	if err := ps.rules.CheckGuestOS(in.GetGuestOs()); err != nil {
		return nil, err
	}
	p := &Profile{OrganizationID: c.OrganizationID, Kind: in.GetWorkloadKind(), AgentIntegrationID: in.GetAgentIntegrationId()}
	for _, path := range settablePaths {
		if err := applyField(p, in, path); err != nil {
			return nil, err
		}
	}
	if p.Priority == sandrunv1.Priority_PRIORITY_UNSPECIFIED {
		p.Priority = DefaultPriority(p.Kind)
	}
	vendor, err := ps.vendorOf(ctx, s.DB.Pool, p)
	if err != nil {
		return nil, s.Internal(ctx, "create runner profile", err)
	}
	if err := ps.rules.Validate(p, vendor); err != nil {
		return nil, err
	}
	if p.TemplateID != "" {
		p.TemplateID, _ = api.NormalizeID("ownsand_template_id", p.TemplateID)
	}
	if err := ps.checkTemplate(ctx, p); err != nil {
		return nil, s.Internal(ctx, "create runner profile", err)
	}
	p.ID = api.NewID()
	claim := p.GitHubLabel() != ""
	if err := ps.prepareGitHubLabelClaim(ctx, p, claim); err != nil {
		return nil, s.Internal(ctx, "prepare GitHub label claim", err)
	}
	// The insert reads create_time and update_time back, so the response
	// reports the stored values at the microsecond precision of the column.
	now := s.NowUTC()
	p.CreateTime, p.UpdateTime = now, now
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := api.LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
			return err
		}
		// Authorize read the membership without a lock. Recheck it under
		// FOR SHARE before any profile or work row is locked, and keep the
		// lock until commit, so a removal or demotion that commits first
		// denies the write and its audit event.
		if err := s.RecheckMembershipLocked(ctx, tx, c, authz.ActionManageRunnerProfiles); err != nil {
			return err
		}
		if err := insert(ctx, tx, p); err != nil {
			return err
		}
		if err := ps.checkGitHubLabelClaim(ctx, tx, p, claim); err != nil {
			return err
		}
		return s.WriteAudit(ctx, tx, api.AuditEvent{
			OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_CREATED, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_RUNNER_PROFILE, TargetID: p.ID,
		})
	})
	if err != nil {
		return nil, s.Internal(ctx, "create runner profile", err)
	}
	ps.changed(ctx, c.OrganizationID)
	return connect.NewResponse(&sandrunv1.CreateRunnerProfileResponse{Profile: p.Proto()}), nil
}

func nullable[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

// insert stores the profile with its create and update time, and sets both
// times of p to the stored values. PostgreSQL stores timestamptz at
// microsecond precision, so the stored values can differ from the times that
// the caller set.
func insert(ctx context.Context, tx pgx.Tx, p *Profile) error {
	maxTTL, noMaxTTL := p.storedMaxTTL()
	err := tx.QueryRow(ctx, `INSERT INTO runner_profiles (runner_profile_id, organization_id, name, workload_kind, agent_integration_id, workspace_path, guest_os,
		base_image, ownsand_template_id, vcpu_count, memory_mib, disk_gib, network_mode, idle_ttl_ms, max_ttl_ms, priority, max_queue_wait_ms, warm_count, create_time, update_time, no_max_ttl)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)
		RETURNING create_time, update_time`,
		p.ID, p.OrganizationID, p.Name, int16(p.Kind), nullable(p.AgentIntegrationID), p.WorkspacePath, int16(p.GuestOS),
		nullable(int16(p.BaseImage)), nullable(p.TemplateID), p.Resources.VCPUCount, p.Resources.MemoryMiB, p.Resources.DiskGiB, int16(p.NetworkMode),
		p.IdleTTL.Milliseconds(), maxTTL, int16(p.Priority), p.MaxQueueWait.Milliseconds(), p.WarmCount, p.CreateTime, p.UpdateTime, noMaxTTL).Scan(&p.CreateTime, &p.UpdateTime)
	if db.IsUniqueViolation(err) {
		return api.ErrAlreadyExists("a runner profile with this name exists")
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" &&
		pgErr.ConstraintName == "runner_profiles_organization_id_agent_integration_id_fkey" {
		return api.ErrNotFound("agent integration")
	}
	return err
}

func (h *Handler) GetRunnerProfile(ctx context.Context, req *connect.Request[sandrunv1.GetRunnerProfileRequest]) (*connect.Response[sandrunv1.GetRunnerProfileResponse], error) {
	s := h.p.svc
	c, err := s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionRead)
	if err != nil {
		return nil, err
	}
	id, err := api.NormalizeID("runner_profile_id", req.Msg.GetRunnerProfileId())
	if err != nil {
		return nil, err
	}
	p, err := h.p.Get(ctx, s.DB.Pool, c.OrganizationID, id)
	if err != nil {
		return nil, s.Internal(ctx, "get runner profile", err)
	}
	return connect.NewResponse(&sandrunv1.GetRunnerProfileResponse{Profile: p.Proto()}), nil
}

func (h *Handler) ListRunnerProfiles(ctx context.Context, req *connect.Request[sandrunv1.ListRunnerProfilesRequest]) (*connect.Response[sandrunv1.ListRunnerProfilesResponse], error) {
	s := h.p.svc
	c, err := s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionRead)
	if err != nil {
		return nil, err
	}
	limit, after, err := api.PageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	kind := req.Msg.GetWorkloadKind()
	if err := api.DefinedEnum("workload_kind", "WorkloadKind", kind, sandrunv1.WorkloadKind_name); err != nil {
		return nil, err
	}
	rows, err := s.DB.Pool.Query(ctx, "SELECT "+profileColumns+` FROM runner_profiles
		WHERE organization_id = $1 AND runner_profile_id > $2 AND ($3 = 0 OR workload_kind = $3) ORDER BY runner_profile_id LIMIT $4`,
		c.OrganizationID, api.AfterKey(after), int16(kind), limit)
	if err != nil {
		return nil, s.Internal(ctx, "list runner profiles", err)
	}
	defer rows.Close()
	resp := &sandrunv1.ListRunnerProfilesResponse{}
	last := ""
	for rows.Next() {
		p, err := Scan(rows)
		if err != nil {
			return nil, s.Internal(ctx, "list runner profiles", err)
		}
		resp.Profiles = append(resp.Profiles, p.Proto())
		last = p.ID
	}
	if err := rows.Err(); err != nil {
		return nil, s.Internal(ctx, "list runner profiles", err)
	}
	resp.NextPageToken = api.NextPageToken(len(resp.Profiles), limit, last)
	return connect.NewResponse(resp), nil
}

// UpdateRunnerProfile applies a field mask and validates the whole result. A
// change applies to runners that start after it.
func (h *Handler) UpdateRunnerProfile(ctx context.Context, req *connect.Request[sandrunv1.UpdateRunnerProfileRequest]) (*connect.Response[sandrunv1.UpdateRunnerProfileResponse], error) {
	ps := h.p
	s := ps.svc
	c, err := s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionManageRunnerProfiles)
	if err != nil {
		return nil, err
	}
	id, err := api.NormalizeID("runner_profile_id", req.Msg.GetRunnerProfileId())
	if err != nil {
		return nil, err
	}
	paths := req.Msg.GetUpdateMask().GetPaths()
	if len(paths) == 0 {
		return nil, api.ErrInvalidf("invalid update_mask: must name at least one path")
	}
	in := req.Msg.GetProfile()
	if in == nil {
		in = &sandrunv1.RunnerProfile{}
	}
	// The mask is applied to a snapshot outside the transaction, because the
	// template check may call OwnSand. The transaction locks the row and
	// writes only when the row still equals the snapshot; otherwise a
	// concurrent update changed it, and the mask is applied again to the
	// new row, so the update does not undo the other one.
	var p *Profile
	for attempt := 1; ; attempt++ {
		if attempt > 1 {
			// A retry repeats the preparatory template and label work, so
			// it needs a current authorization decision like the first
			// attempt. The transaction of the attempt rechecks it again
			// under a lock.
			c, err = s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionManageRunnerProfiles)
			if err != nil {
				return nil, err
			}
		}
		p, err = ps.applyUpdate(ctx, c, id, in, paths)
		if !errors.Is(err, errProfileChanged) {
			break
		}
		if attempt == maxUpdateAttempts {
			return nil, api.ErrPrecondition("the runner profile changed meanwhile; try again")
		}
	}
	if err != nil {
		return nil, s.Internal(ctx, "update runner profile", err)
	}
	ps.changed(ctx, c.OrganizationID)
	return connect.NewResponse(&sandrunv1.UpdateRunnerProfileResponse{Profile: p.Proto()}), nil
}

// maxUpdateAttempts bounds the retries of UpdateRunnerProfile after
// concurrent updates of the same profile.
const maxUpdateAttempts = 3

// errProfileChanged tells UpdateRunnerProfile that the row changed after it
// read its snapshot.
var errProfileChanged = errors.New("the runner profile changed meanwhile")

// sameRow reports whether two reads of a profile row are equal.
func sameRow(a, b *Profile) bool {
	x, y := *a, *b
	if !x.CreateTime.Equal(y.CreateTime) || !x.UpdateTime.Equal(y.UpdateTime) {
		return false
	}
	x.CreateTime, x.UpdateTime, y.CreateTime, y.UpdateTime = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	return x == y
}

// applyUpdate reads the profile, applies the mask, validates the result and
// writes it. It returns errProfileChanged when the row changed between the
// read and the write.
func (ps *Profiles) applyUpdate(ctx context.Context, c api.Caller, id string, in *sandrunv1.RunnerProfile, paths []string) (*Profile, error) {
	s := ps.svc
	p, err := ps.Get(ctx, s.DB.Pool, c.OrganizationID, id)
	if err != nil {
		return nil, err
	}
	snapshot := *p
	claim, err := ps.prepareUpdate(ctx, p, &snapshot, in, paths)
	if err != nil {
		return nil, ps.staleOrOriginal(ctx, c, id, &snapshot, err)
	}
	// The update reads update_time back, so the response reports the stored
	// value at the microsecond precision of the column.
	p.UpdateTime = s.NowUTC()
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := api.LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
			return err
		}
		// Authorize read the membership without a lock. Recheck it under
		// FOR SHARE before any profile or work row is locked, and keep the
		// lock until commit, so a removal or demotion that commits first
		// denies the write and its audit event.
		if err := s.RecheckMembershipLocked(ctx, tx, c, authz.ActionManageRunnerProfiles); err != nil {
			return err
		}
		current, err := Scan(tx.QueryRow(ctx, "SELECT "+profileColumns+" FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2 FOR UPDATE", c.OrganizationID, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return api.ErrNotFound("runner profile")
		}
		if err != nil {
			return err
		}
		if !sameRow(current, &snapshot) {
			return errProfileChanged
		}
		maxTTL, noMaxTTL := p.storedMaxTTL()
		err = tx.QueryRow(ctx, `UPDATE runner_profiles SET name = $3, workspace_path = $4, guest_os = $5, base_image = $6, ownsand_template_id = $7,
			vcpu_count = $8, memory_mib = $9, disk_gib = $10, network_mode = $11, idle_ttl_ms = $12, max_ttl_ms = $13, priority = $14,
			max_queue_wait_ms = $15, warm_count = $16, update_time = $17, no_max_ttl = $18, warm_revision = gen_random_uuid(),
			warm_retry_link_revision = NULL, warm_failures = 0, warm_create_rejections = 0, warm_retry_after = NULL
			WHERE organization_id = $1 AND runner_profile_id = $2
			RETURNING update_time`,
			c.OrganizationID, id, p.Name, p.WorkspacePath, int16(p.GuestOS), nullable(int16(p.BaseImage)), nullable(p.TemplateID),
			p.Resources.VCPUCount, p.Resources.MemoryMiB, p.Resources.DiskGiB, int16(p.NetworkMode), p.IdleTTL.Milliseconds(), maxTTL,
			int16(p.Priority), p.MaxQueueWait.Milliseconds(), p.WarmCount, p.UpdateTime, noMaxTTL).Scan(&p.UpdateTime)
		if db.IsUniqueViolation(err) {
			return api.ErrAlreadyExists("a runner profile with this name exists")
		}
		if err != nil {
			return err
		}
		if err := ps.checkGitHubLabelClaim(ctx, tx, p, claim); err != nil {
			return err
		}
		return s.WriteAudit(ctx, tx, api.AuditEvent{
			OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_UPDATED, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_RUNNER_PROFILE, TargetID: id,
		})
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

// prepareUpdate applies the mask to p, which holds the snapshot row, and runs
// the checks that need no transaction: the guest OS, the whole-profile rules,
// the template check and the preparation of a GitHub label claim. It reports
// whether the update claims a GitHub label name. Its errors derive from the
// snapshot only, so applyUpdate checks them against the current row.
func (ps *Profiles) prepareUpdate(ctx context.Context, p, snapshot *Profile, in *sandrunv1.RunnerProfile, paths []string) (claim bool, err error) {
	oldTemplate := p.TemplateID
	// Reject an unsupported effective guest OS before the mask is applied, so a
	// legacy WINDOWS profile gets the guest OS guidance even when the mask
	// names an unrelated field that fails. The mask can replace the guest OS.
	guest := p.GuestOS
	if contains(paths, "guest_os") {
		guest = in.GetGuestOs()
	}
	if err := ps.rules.CheckGuestOS(guest); err != nil {
		return false, err
	}
	if err := applyUpdateMask(p, in, paths); err != nil {
		return false, err
	}
	vendor, err := ps.vendorOf(ctx, ps.svc.DB.Pool, p)
	if err != nil {
		return false, err
	}
	if err := ps.rules.Validate(p, vendor); err != nil {
		return false, err
	}
	if p.TemplateID != "" {
		p.TemplateID, _ = api.NormalizeID("ownsand_template_id", p.TemplateID)
	}
	if p.TemplateID != oldTemplate || contains(paths, "guest_os") {
		if err := ps.checkTemplate(ctx, p); err != nil {
			return false, err
		}
	}
	claim = p.GitHubLabel() != "" && p.Name != snapshot.Name
	if err := ps.prepareGitHubLabelClaim(ctx, p, claim); err != nil {
		return false, err
	}
	return claim, nil
}

// staleOrOriginal decides what a failed preparation of an update means. The
// preparation ran on a snapshot, so a concurrent commit can have made its error
// stale: a mask that the snapshot rejects can be valid on the current row.
// When the stored row no longer equals the snapshot, it returns
// errProfileChanged and UpdateRunnerProfile applies the mask again to the new
// row under the same attempt limit. Otherwise, or when the row cannot be read
// again, it returns the original error, so a mask that is invalid on a stable
// row keeps its error.
func (ps *Profiles) staleOrOriginal(ctx context.Context, c api.Caller, id string, snapshot *Profile, cause error) error {
	if ctx.Err() != nil {
		return cause
	}
	current, err := ps.Get(ctx, ps.svc.DB.Pool, c.OrganizationID, id)
	if err != nil {
		ps.svc.Logger.WarnContext(ctx, "runner_profile_update_revalidation_read_failed", slog.String("organization_id", c.OrganizationID), slog.String("runner_profile_id", id), slog.Any("error", err))
		return cause
	}
	if sameRow(current, snapshot) {
		return cause
	}
	ps.svc.Logger.InfoContext(ctx, "runner_profile_update_snapshot_stale", slog.String("organization_id", c.OrganizationID), slog.String("runner_profile_id", id), slog.Any("rejected_error", cause))
	return errProfileChanged
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// DeleteRunnerProfile runs the deletion hooks of the work layer and deletes
// the profile.
func (h *Handler) DeleteRunnerProfile(ctx context.Context, req *connect.Request[sandrunv1.DeleteRunnerProfileRequest]) (*connect.Response[sandrunv1.DeleteRunnerProfileResponse], error) {
	ps := h.p
	s := ps.svc
	c, err := s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionManageRunnerProfiles)
	if err != nil {
		return nil, err
	}
	id, err := api.NormalizeID("runner_profile_id", req.Msg.GetRunnerProfileId())
	if err != nil {
		return nil, err
	}
	if _, err := ps.Get(ctx, s.DB.Pool, c.OrganizationID, id); err != nil {
		return nil, s.Internal(ctx, "delete runner profile", err)
	}
	// The cleanup below is not reversible, so the locked recheck of the
	// membership must pass in the transaction that starts it.
	var claimed []func(context.Context)
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := ps.lockForDeletion(ctx, tx, c, id); err != nil {
			return err
		}
		for _, hook := range ps.hooks {
			if hook.Claim == nil {
				continue
			}
			after, err := hook.Claim(ctx, tx, c.OrganizationID, id)
			if err != nil {
				return fmt.Errorf("runner profile deletion hook %s: %w", hook.Name, err)
			}
			if after != nil {
				claimed = append(claimed, after)
			}
		}
		return nil
	})
	if err != nil {
		return nil, s.Internal(ctx, "claim runner profile work", err)
	}
	for _, after := range claimed {
		after(ctx)
	}
	for _, hook := range ps.hooks {
		if hook.Prepare == nil {
			continue
		}
		if err := hook.Prepare(ctx, c.OrganizationID, id); err != nil {
			s.Logger.WarnContext(ctx, "runner_profile_deletion_prepare_failed", slog.String("hook", hook.Name), slog.String("runner_profile_id", id), slog.Any("error", err))
			return nil, s.Internal(ctx, "prepare runner profile deletion", err)
		}
	}
	var afterCommit []func(context.Context)
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := ps.lockForDeletion(ctx, tx, c, id); err != nil {
			return err
		}
		for _, hook := range ps.hooks {
			if hook.InTx == nil {
				continue
			}
			after, err := hook.InTx(ctx, tx, c.OrganizationID, id)
			if err != nil {
				return fmt.Errorf("runner profile deletion hook %s: %w", hook.Name, err)
			}
			if after != nil {
				afterCommit = append(afterCommit, after)
			}
		}
		if _, err := tx.Exec(ctx, "DELETE FROM runner_profiles WHERE runner_profile_id = $1", id); err != nil {
			return err
		}
		return s.WriteAudit(ctx, tx, api.AuditEvent{
			OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_DELETED, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_RUNNER_PROFILE, TargetID: id,
		})
	})
	if err != nil {
		return nil, s.Internal(ctx, "delete runner profile", err)
	}
	for _, after := range afterCommit {
		after(ctx)
	}
	ps.changed(ctx, c.OrganizationID)
	return connect.NewResponse(&sandrunv1.DeleteRunnerProfileResponse{}), nil
}

// lockForDeletion takes the locks of a profile deletion write. Authorize read
// the membership without a lock, so it rechecks it under FOR SHARE before any
// profile or work row is locked and keeps the lock until commit: a removal or
// demotion that commits first denies the write and its audit event.
func (ps *Profiles) lockForDeletion(ctx context.Context, tx pgx.Tx, c api.Caller, id string) error {
	if err := api.LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
		return err
	}
	if err := ps.svc.RecheckMembershipLocked(ctx, tx, c, authz.ActionManageRunnerProfiles); err != nil {
		return err
	}
	var locked int
	err := tx.QueryRow(ctx, "SELECT 1 FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2 FOR UPDATE", c.OrganizationID, id).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.ErrNotFound("runner profile")
	}
	return err
}
