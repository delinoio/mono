// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	sandrun "github.com/delinoio/mono/protos/delino/sandrun/v1"
	rpc "github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

type TokenSource interface {
	Token(context.Context) (string, error)
}

type Profiles struct {
	tokens        TokenSource
	organizations rpc.OrganizationServiceClient
	sessions      rpc.DevSessionServiceClient
}

type profileLookupStep string

const (
	profileToken profileLookupStep = "token"
	profileOrgs  profileLookupStep = "list_organizations"
	profileList  profileLookupStep = "list_dev_session_profiles"
)

func logProfileLookupFailure(ctx context.Context, step profileLookupStep, err error) {
	logger, ok := ctx.Value(requestLoggerKey{}).(*slog.Logger)
	if !ok {
		logger = slog.Default()
	}
	logger.WarnContext(ctx, "sandflow_list_runner_profiles_failed", "step", string(step), "code", connect.CodeOf(err).String())
}

func NewProfiles(origin string, tokens TokenSource) *Profiles {
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Profiles{tokens: tokens, organizations: rpc.NewOrganizationServiceClient(client, origin), sessions: rpc.NewDevSessionServiceClient(client, origin)}
}

func (s *Service) ListRunnerProfiles(ctx context.Context, r *connect.Request[v1.ListRunnerProfilesRequest]) (*connect.Response[v1.ListRunnerProfilesResponse], error) {
	org := r.Msg.OrganizationId
	if grant := grantFor(ctx); grant.OrganizationID != "" && org != grant.OrganizationID {
		return nil, rpcError(connect.CodePermissionDenied, "profile organization mismatch")
	}
	if org != "" && !validID(org) {
		return nil, invalid("invalid organization")
	}
	unavailable := rpcError(connect.CodeUnavailable, "could not list SandRun profiles")
	token, err := s.Profiles.tokens.Token(ctx)
	if err != nil {
		logProfileLookupFailure(ctx, profileToken, err)
		return nil, unavailable
	}
	authorize := func(header http.Header) {
		header.Set("Authorization", "Bearer "+token)
		header.Set("Delino-Acting-User", owner(ctx))
	}
	out := new(v1.ListRunnerProfilesResponse)
	if org == "" {
		req := connect.NewRequest(&sandrun.ListOrganizationsRequest{PageSize: 100, PageToken: r.Msg.PageToken})
		authorize(req.Header())
		res, err := s.Profiles.organizations.ListOrganizations(ctx, req)
		if err != nil {
			logProfileLookupFailure(ctx, profileOrgs, err)
			return nil, unavailable
		}
		for _, o := range res.Msg.Organizations {
			out.Organizations = append(out.Organizations, &v1.Organization{OrganizationId: o.OrganizationId, Name: o.Name})
		}
		out.NextPageToken = res.Msg.NextPageToken
	} else {
		req := connect.NewRequest(&sandrun.ListDevSessionProfilesRequest{OrganizationId: org, PageSize: 100, PageToken: r.Msg.PageToken})
		authorize(req.Header())
		res, err := s.Profiles.sessions.ListDevSessionProfiles(ctx, req)
		if err != nil {
			logProfileLookupFailure(ctx, profileList, err)
			return nil, unavailable
		}
		for _, p := range res.Msg.Profiles {
			if p.GuestOs == sandrun.GuestOs_GUEST_OS_LINUX {
				out.Profiles = append(out.Profiles, &v1.RunnerProfile{RunnerProfileId: p.RunnerProfileId, Name: p.Name})
			}
		}
		out.NextPageToken = res.Msg.NextPageToken
	}
	return connect.NewResponse(out), nil
}
