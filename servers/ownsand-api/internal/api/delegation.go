// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	rpc "github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
)

const actingUserHeader = "Delino-Acting-User"

func delegatedProcedure(procedure string) bool {
	switch procedure {
	case rpc.DeviceServiceListDevicesProcedure, rpc.DeviceServiceGetDeviceProcedure,
		rpc.OrganizationServiceListOrganizationsProcedure, rpc.OrganizationServiceGetOrganizationProcedure:
		return true
	}
	service, _, _ := strings.Cut(strings.TrimPrefix(procedure, "/"), "/")
	switch service {
	case rpc.WarmPoolServiceName, rpc.SandboxServiceName, rpc.SnapshotServiceName, rpc.DataPathServiceName, rpc.RelayServiceName:
		return true
	}
	return false
}

func validActingUser(users []string) bool {
	if len(users) != 1 {
		return false
	}
	id := users[0]
	// A proxy may fold repeated headers into a comma-separated list.
	return len(id) <= 128 && utf8.ValidString(id) && strings.TrimSpace(id) != "" &&
		!strings.Contains(id, ",") && !strings.ContainsFunc(id, unicode.IsControl)
}

func (a *Authenticator) delegated(ctx context.Context, header http.Header) (auth.Principal, error) {
	var none auth.Principal
	if len(header.Values(productaccess.ManagedOrganizationHeader)) != 0 {
		return none, errInvalidf("managed and delegated identities cannot be combined")
	}
	scheme, raw, ok := strings.Cut(header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return none, errUnauthenticated("missing bearer credential")
	}
	raw = strings.TrimSpace(raw)
	if auth.ClassifySecret(raw) != auth.SecretUnknown {
		return none, errInvalidf("%s requires a delegated token", actingUserHeader)
	}
	v, ok := a.Logto.(interface {
		ValidateDelegated(context.Context, string) (string, error)
	})
	if !ok {
		return none, errInvalidf("%s requires a delegated token", actingUserHeader)
	}
	client, err := v.ValidateDelegated(ctx, raw)
	if errors.Is(err, auth.ErrUserToken) {
		return none, errInvalidf("%s requires a delegated token", actingUserHeader)
	}
	if err != nil {
		return none, tokenError(err, "invalid service credential")
	}
	s := a.Service
	if s == nil || s.Directory == nil || s.Fixture != nil || client == "" || !slices.Contains(s.ActForUserClientIDs, client) {
		return none, errPermission("unknown delegated client")
	}
	users := header.Values(actingUserHeader)
	if !validActingUser(users) {
		return none, errUnauthenticated("invalid acting user")
	}
	return auth.Principal{Kind: pb.PrincipalKind_PRINCIPAL_KIND_USER, ID: users[0], DelegatedClient: client}, nil
}
