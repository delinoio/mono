// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/membership"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sessions"
)

type organizations struct{ *Service }

func (s organizations) ListOrganizations(ctx context.Context, r *connect.Request[pb.ListOrganizationsRequest]) (*connect.Response[pb.ListOrganizationsResponse], error) {
	size, err := pageSize(r.Msg.PageSize)
	if err != nil {
		return nil, err
	}
	c := from(ctx)
	if err := s.Limits.RPC(c.procedure, c.user, ""); err != nil {
		return nil, err
	}

	if c.keyID != "" {
		if r.Msg.PageToken != "" {
			return nil, invalidf("invalid page_token")
		}
		grant, err := s.Directory.RequireGrant(ctx, c.user, c.org, "", c.memberID, membership.Member)
		if err != nil {
			return nil, err
		}
		if err := s.touchKey(ctx, c); err != nil {
			return nil, err
		}
		return connect.NewResponse(&pb.ListOrganizationsResponse{Organizations: []*pb.Organization{{OrganizationId: c.org, Name: grant.Name, CallerRole: membership.Role(grant)}}}), nil
	}
	grants, next, err := s.Directory.Client.List(ctx, c.user, int32(size), r.Msg.PageToken)
	if connect.CodeOf(err) == connect.CodeInvalidArgument {
		return nil, invalidf("invalid page_token")
	}
	if err != nil {
		return nil, membership.ErrUnavailable
	}
	out := &pb.ListOrganizationsResponse{NextPageToken: next}
	for _, grant := range grants {
		out.Organizations = append(out.Organizations, &pb.Organization{OrganizationId: grant.OrganizationID, Name: grant.Name, CallerRole: membership.Role(grant)})
	}
	return connect.NewResponse(out), nil
}

type settings struct {
	profiles  []string
	pause     time.Duration
	retention *int32 // days; nil is unlimited
	updated   *time.Time
}

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func loadSettings(ctx context.Context, q querier, org, lock string) (settings, error) {
	days := int32(sessions.DefaultRetentionDays)
	v := settings{pause: sessions.DefaultPauseDelay, retention: &days}
	var seconds int64
	err := q.QueryRow(ctx, `SELECT allowed_runner_profile_ids::text[],pause_delay_seconds,paused_session_retention_days,update_time
 FROM organization_settings WHERE organization_id=$1`+lock, org).Scan(&v.profiles, &seconds, &v.retention, &v.updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, nil
	}
	v.pause = time.Duration(seconds) * time.Second
	return v, err
}
func (v settings) proto(org string) *pb.OrganizationSettings {
	p := &pb.OrganizationSettings{OrganizationId: org, AllowedRunnerProfileIds: v.profiles, PauseDelay: durationpb.New(v.pause),
		PausedSessionRetention: &pb.PausedSessionRetention{Retention: &pb.PausedSessionRetention_Unlimited{Unlimited: true}}}
	if v.retention != nil {
		p.PausedSessionRetention.Retention = &pb.PausedSessionRetention_Duration{Duration: durationpb.New(time.Duration(*v.retention) * day)}
	}
	if v.updated != nil {
		p.UpdateTime = timestamppb.New(*v.updated)
	}
	return p
}

const (
	day         = 24 * time.Hour
	maxProfiles = 1000
)

func lockSettings(ctx context.Context, tx pgx.Tx, org, user string) (settings, error) {
	if err := membership.Lock(ctx, tx, from(ctx).memberID); err != nil {
		return settings{}, err
	}
	// Take the write lock mode before locking the row. Organization cleanup
	// takes SHARE ROW EXCLUSIVE on this table before it deletes the row.
	if _, err := tx.Exec(ctx, "LOCK TABLE organization_settings IN ROW EXCLUSIVE MODE"); err != nil {
		return settings{}, err
	}
	v, err := loadSettings(ctx, tx, org, " FOR UPDATE")
	if err != nil || v.updated != nil {
		return v, err
	}
	// SELECT FOR UPDATE cannot lock a missing row. Insert the default row
	// or lock the row that a concurrent writer inserted first.
	if _, err := tx.Exec(ctx, `INSERT INTO organization_settings(organization_id,updated_by) VALUES($1,$2)
 ON CONFLICT(organization_id) DO UPDATE SET organization_id=excluded.organization_id`, org, user); err != nil {
		return settings{}, err
	}
	return loadSettings(ctx, tx, org, " FOR UPDATE")
}

func (s organizations) GetOrganizationSettings(ctx context.Context, r *connect.Request[pb.GetOrganizationSettingsRequest]) (*connect.Response[pb.GetOrganizationSettingsResponse], error) {
	_, org, err := s.authorize(ctx, r.Msg.OrganizationId, membership.Member)
	if err != nil {
		return nil, err
	}
	v, err := loadSettings(ctx, s.DB.Pool, org, "")
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.GetOrganizationSettingsResponse{Settings: v.proto(org)}), nil
}

// whole returns the duration when it is a multiple of unit in [low, high].
func whole(d *durationpb.Duration, unit, low, high time.Duration) (time.Duration, bool) {
	if !d.IsValid() {
		return 0, false
	}
	v := d.AsDuration()
	return v, v%unit == 0 && v >= low && v <= high
}

func (s organizations) UpdateOrganizationSettings(ctx context.Context, r *connect.Request[pb.UpdateOrganizationSettingsRequest]) (*connect.Response[pb.UpdateOrganizationSettingsResponse], error) {
	user, org, err := s.authorize(ctx, r.Msg.OrganizationId, membership.Manager)
	if err != nil {
		return nil, err
	}
	in := r.Msg.Settings
	if id := in.GetOrganizationId(); id != "" && !strings.EqualFold(id, org) {
		return nil, invalidf("invalid settings.organization_id: must equal organization_id")
	}
	if len(r.Msg.UpdateMask.GetPaths()) == 0 {
		return nil, invalidf("invalid update_mask: must name at least one path")
	}
	var change []func(*settings)
	var requested []string
	var paths []string
	seenPaths := make(map[string]struct{})
	for _, path := range r.Msg.UpdateMask.GetPaths() {
		if _, seen := seenPaths[path]; seen {
			continue
		}
		seenPaths[path] = struct{}{}
		paths = append(paths, path)
		switch path {
		case "allowed_runner_profile_ids":
			seenIDs := make(map[string]struct{})
			for _, id := range in.GetAllowedRunnerProfileIds() {
				id, err := canonical("allowed_runner_profile_ids", id)
				if err != nil {
					return nil, err
				}
				if _, seen := seenIDs[id]; seen {
					continue
				}
				if len(requested) == maxProfiles {
					return nil, invalidf("invalid allowed_runner_profile_ids: must have at most 1000 entries")
				}
				seenIDs[id] = struct{}{}
				requested = append(requested, id)
			}
			change = append(change, func(v *settings) { v.profiles = requested })
		case "pause_delay":
			delay := sessions.DefaultPauseDelay
			if d := in.GetPauseDelay(); d != nil {
				var ok bool
				if delay, ok = whole(d, time.Second, time.Minute, day); !ok {
					return nil, invalidf("invalid pause_delay: must be 1 minute to 24 hours in whole seconds")
				}
			}
			change = append(change, func(v *settings) { v.pause = delay })
		case "paused_session_retention":
			days := int32(sessions.DefaultRetentionDays)
			retention := &days
			switch v := in.GetPausedSessionRetention().GetRetention().(type) {
			case nil:
			case *pb.PausedSessionRetention_Unlimited:
				if !v.Unlimited {
					return nil, invalidf("invalid paused_session_retention: unlimited must be true")
				}
				retention = nil
			case *pb.PausedSessionRetention_Duration:
				d, ok := whole(v.Duration, day, day, 365*day)
				if !ok {
					return nil, invalidf("invalid paused_session_retention: must be 1 to 365 days in whole days")
				}
				days = int32(d / day)
			}
			change = append(change, func(v *settings) { v.retention = retention })
		default:
			return nil, invalidf("invalid update_mask: must name only settings that can change")
		}
	}
	var resolved []*sandrunv1.DevSessionProfile
	_, updateProfiles := seenPaths["allowed_runner_profile_ids"]
	if updateProfiles {
		if resolved, err = sandrun.Profiles(ctx, s.SandRun, user, org); err != nil {
			return nil, sessions.Upstream(err)
		}
	}
	var v settings
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		if v, err = lockSettings(ctx, tx, org, user); err != nil {
			return err
		}
		if updateProfiles {
			if err := checkProfiles(v.profiles, requested, resolved); err != nil {
				return err
			}
		}
		for _, fn := range change {
			fn(&v)
		}
		if v.profiles == nil {
			v.profiles = []string{}
		}
		if err := membership.QueueActivation(ctx, tx, from(ctx).memberID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `UPDATE organization_settings SET allowed_runner_profile_ids=$2::text[]::uuid[],pause_delay_seconds=$3,paused_session_retention_days=$4,
 updated_by=$5,update_time=clock_timestamp() WHERE organization_id=$1 RETURNING update_time`, org, v.profiles, int64(v.pause/time.Second), v.retention, user).Scan(&v.updated)
	})
	if err != nil {
		return nil, err
	}
	s.Log.InfoContext(ctx, "organization_settings_updated", "organization_id", org, "user_id", user, "paths", paths)
	return connect.NewResponse(&pb.UpdateOrganizationSettingsResponse{Settings: v.proto(org)}), nil
}

func (s organizations) AllowRunnerProfile(ctx context.Context, r *connect.Request[pb.AllowRunnerProfileRequest]) (*connect.Response[pb.AllowRunnerProfileResponse], error) {
	user, org, err := s.authorize(ctx, r.Msg.OrganizationId, membership.Manager)
	if err != nil {
		return nil, err
	}
	id, err := canonical("runner_profile_id", r.Msg.RunnerProfileId)
	if err != nil {
		return nil, err
	}
	v, err := loadSettings(ctx, s.DB.Pool, org, "")
	if err != nil {
		return nil, err
	}
	if slices.Contains(v.profiles, id) {
		return connect.NewResponse(&pb.AllowRunnerProfileResponse{Settings: v.proto(org)}), nil
	}

	// Resolve the new profile without holding database locks. The locked
	// list decides whether the result is needed or another caller added it.
	resolved, err := sandrun.Profiles(ctx, s.SandRun, user, org)
	var profileErr error
	if err != nil {
		profileErr = sessions.Upstream(err)
	} else {
		profileErr = checkProfiles(nil, []string{id}, resolved)
	}
	added := false
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		if v, err = lockSettings(ctx, tx, org, user); err != nil {
			return err
		}
		if slices.Contains(v.profiles, id) {
			return nil
		}
		if len(v.profiles) >= maxProfiles {
			return invalidf("invalid allowed_runner_profile_ids: must have at most %d entries", maxProfiles)
		}
		if profileErr != nil {
			return profileErr
		}
		if err := membership.QueueActivation(ctx, tx, from(ctx).memberID); err != nil {
			return err
		}
		v.profiles = append(v.profiles, id)
		added = true
		return tx.QueryRow(ctx, `UPDATE organization_settings SET allowed_runner_profile_ids=$2::text[]::uuid[],
 updated_by=$3,update_time=clock_timestamp() WHERE organization_id=$1 RETURNING update_time`, org, v.profiles, user).Scan(&v.updated)
	})
	if err != nil {
		return nil, err
	}
	if added {
		s.Log.InfoContext(ctx, "organization_runner_profile_allowed", "organization_id", org, "user_id", user, "runner_profile_id", id)
	}
	return connect.NewResponse(&pb.AllowRunnerProfileResponse{Settings: v.proto(org)}), nil
}

// checkProfiles accepts selectable profiles and stored IDs that SandRun no
// longer returns. An unknown new ID and a profile that is not selectable fail.
func checkProfiles(stored, requested []string, resolved []*sandrunv1.DevSessionProfile) error {
	for _, id := range requested {
		i := slices.IndexFunc(resolved, func(p *sandrunv1.DevSessionProfile) bool { return strings.EqualFold(p.RunnerProfileId, id) })
		switch {
		case i < 0 && slices.Contains(stored, id):
		case i < 0:
			return invalidf("invalid allowed_runner_profile_ids: runner profile %s does not exist", id)
		case len(sessions.Ineligibility(resolved[i])) > 0:
			return invalidf("invalid allowed_runner_profile_ids: runner profile %s cannot be selected", id)
		}
	}
	return nil
}

func (s organizations) ListRunnerProfiles(ctx context.Context, r *connect.Request[pb.ListRunnerProfilesRequest]) (*connect.Response[pb.ListRunnerProfilesResponse], error) {
	user, org, err := s.authorize(ctx, r.Msg.OrganizationId, membership.Member)
	if err != nil {
		return nil, err
	}
	size, err := pageSize(r.Msg.PageSize)
	if err != nil {
		return nil, err
	}
	res, err := s.SandRun.ListDevSessionProfiles(ctx, user, &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: org, PageSize: int32(size), PageToken: r.Msg.PageToken})
	if err != nil {
		if sandrun.Code(err) == connect.CodeInvalidArgument {
			return nil, invalidf("invalid page_token")
		}
		return nil, sessions.Upstream(err)
	}
	v, err := loadSettings(ctx, s.DB.Pool, org, "")
	if err != nil {
		return nil, err
	}
	out := &pb.ListRunnerProfilesResponse{NextPageToken: res.NextPageToken}
	for _, p := range res.Profiles {
		reasons := sessions.Ineligibility(p)
		out.Profiles = append(out.Profiles, &pb.RunnerProfile{RunnerProfileId: p.RunnerProfileId, Name: p.Name, GuestOs: pb.GuestOs(p.GuestOs),
			VcpuCount: p.GetResources().GetVcpuCount(), MemoryMib: p.GetResources().GetMemoryMib(), DiskGib: p.GetResources().GetDiskGib(),
			Allowed: slices.Contains(v.profiles, strings.ToLower(p.RunnerProfileId)), Selectable: len(reasons) == 0, Ineligibility: reasons})
	}
	return connect.NewResponse(out), nil
}
