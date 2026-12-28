// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/native"
	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/internal/usage"
)

type accessDirectory interface {
	Check(context.Context, string, string) (productaccess.Grant, error)
	Activate(context.Context, string, string) error
}

func accessDenied() error {
	return connect.NewError(connect.CodePermissionDenied, errors.New("Gateway organization access required"))
}

func (s *server) selected(ctx context.Context, subject string, header http.Header) (identity.DirectoryMember, error) {
	ids := header.Values(productaccess.OrganizationHeader)
	if len(ids) != 1 || !uuidv7.Valid(ids[0]) {
		return identity.DirectoryMember{}, accessDenied()
	}
	return s.check(ctx, subject, ids[0])
}

func (s *server) check(ctx context.Context, subject, organization string) (identity.DirectoryMember, error) {
	grant, err := s.directory.Check(ctx, subject, organization)
	if errors.Is(err, productaccess.ErrDenied) {
		return identity.DirectoryMember{}, accessDenied()
	}
	if err != nil || grant.OrganizationID != organization || !uuidv7.Valid(grant.MembershipID) {
		return identity.DirectoryMember{}, connect.NewError(connect.CodeUnavailable, errors.New("organization directory unavailable"))
	}
	member := identity.DirectoryMember{Organization: organization, Membership: grant.MembershipID, Subject: subject}
	switch grant.Role {
	case accounts.ProductRole_PRODUCT_ROLE_ADMIN:
		member.Role = identity.Admin
	case accounts.ProductRole_PRODUCT_ROLE_MEMBER:
		member.Role = identity.Member
	default:
		return identity.DirectoryMember{}, accessDenied()
	}
	return member, nil
}

func (s *server) authenticate(ctx context.Context, header http.Header) (string, error) {
	subject, err := s.subject(ctx, header)
	if err != nil || s.directory == nil {
		return subject, err
	}
	member, err := s.selected(ctx, subject, header)
	if err != nil {
		return "", err
	}
	return member.Membership, nil
}

func (s *server) infer(w http.ResponseWriter, req *http.Request) {
	if s.directory == nil {
		s.engine.Infer(w, req)
		return
	}
	s.engine.InferMember(w, req, func(owner identity.DirectoryMember) (bool, error) {
		current, err := s.check(req.Context(), owner.Subject, owner.Organization)
		if connect.CodeOf(err) == connect.CodePermissionDenied {
			return false, nil
		}
		if err != nil || current.Membership != owner.Membership {
			return false, err
		}
		if s.allowUsage != nil && native.StartsInference(req.Method, req.URL.Path) {
			if err = s.allowUsage(req.Context(), owner.Organization); errors.Is(err, usage.ErrBlocked) {
				return false, nil
			}
		}
		return err == nil, err
	})
}

func (s *server) activations(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		err := s.engine.DeliverActivations(ctx, func(ctx context.Context, organization, membership string) bool {
			err := s.directory.Activate(ctx, organization, membership)
			if err == nil || errors.Is(err, productaccess.ErrDenied) {
				return true
			}
			slog.WarnContext(ctx, "gateway_activation_deferred", "organization", organization)
			return false
		})
		if err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "gateway_activation_store_failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
