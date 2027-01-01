// SPDX-License-Identifier: FSL-1.1-ALv2

package productaccess

import (
	"context"
	"errors"
	"net/http"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	v1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	rpc "github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/internal/connectcode"
	"github.com/delinoio/mono/servers/internal/logtomachine"
)

const (
	Audience                  = "https://accounts.api.delino.io"
	ManagedOrganizationHeader = "Delino-Managed-Organization"
	ManagedScope              = "ownsand:run-sandboxes"
	OrganizationHeader        = "Delino-Organization-Id"
)

var (
	ErrDenied      = errors.New("product access denied")
	ErrUnavailable = errors.New("organization directory unavailable")
)

// Code identifies why a directory operation failed. It is the name of the
// Accounts Connect code, or a fixed marker for a failure without an Accounts
// response. It never contains response text or credentials.
type Code string

const (
	CodeTokenFetch      Code = "token_fetch"
	CodeInvalidResponse Code = "invalid_response"
	CodeInvalidRequest  Code = "invalid_request"
	CodeUnknown         Code = "unknown"
)

// Failure carries the failure code of a directory operation. errors.Is still
// matches ErrDenied or ErrUnavailable, and CodeOf returns the bounded code.
type Failure struct {
	outcome error
	code    Code
}

func (failure *Failure) Error() string { return failure.outcome.Error() }

func (failure *Failure) Unwrap() error { return failure.outcome }

// CodeOf returns the failure code carried by a productaccess error.
func CodeOf(err error) (Code, bool) {
	var failure *Failure
	if errors.As(err, &failure) {
		return failure.code, true
	}
	return "", false
}

func newFailure(outcome error, code Code) error {
	return &Failure{outcome: outcome, code: code}
}

func accountsCode(err error) Code {
	return Code(connectcode.Of(err).String())
}

func failureOf(err error, outcome error) error {
	if _, ok := CodeOf(err); ok {
		return err
	}
	return newFailure(outcome, accountsCode(err))
}

type Client struct {
	service rpc.ProductAccessServiceClient
	product v1.Product
}

func New(origin, endpoint, clientID, secret string, product v1.Product) *Client {
	tokens := logtomachine.New(endpoint, clientID, secret, Audience, "accounts:product-access")
	auth := connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			token, err := tokens.Token(ctx)
			if err != nil || token == "" {
				return nil, newFailure(ErrUnavailable, CodeTokenFetch)
			}
			req.Header().Set("Authorization", "Bearer "+token)
			return next(ctx, req)
		}
	})
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Client{service: rpc.NewProductAccessServiceClient(client, origin, connect.WithInterceptors(auth)), product: product}
}

type Grant struct {
	OrganizationID string
	MembershipID   string
	Role           v1.ProductRole
	Name           string
	Created        time.Time
	Owner          bool
}

type Membership struct {
	ID                  string
	OrganizationDeleted bool
}

func (client *Client) Membership(ctx context.Context, user, organization string) (Membership, error) {
	response, err := client.service.GetMembershipState(ctx, connect.NewRequest(&v1.GetMembershipStateRequest{Product: client.product, UserId: user, OrganizationId: organization}))
	if err != nil {
		return Membership{}, failureOf(err, ErrUnavailable)
	}
	member := response.Msg.MembershipId
	switch response.Msg.State {
	case v1.MembershipState_MEMBERSHIP_STATE_CURRENT:
		if uuidv7.Valid(member) {
			return Membership{ID: member}, nil
		}
	case v1.MembershipState_MEMBERSHIP_STATE_ABSENT:
		if member == "" {
			return Membership{}, nil
		}
	case v1.MembershipState_MEMBERSHIP_STATE_ORGANIZATION_DELETED:
		if member == "" {
			return Membership{OrganizationDeleted: true}, nil
		}
	}
	return Membership{}, newFailure(ErrUnavailable, CodeInvalidResponse)
}

func (client *Client) Check(ctx context.Context, user, organization string) (Grant, error) {
	return client.check(ctx, user, organization, "")
}

func (client *Client) CheckDelegated(ctx context.Context, user, organization, clientID string) (Grant, error) {
	if clientID == "" {
		return Grant{}, newFailure(ErrDenied, CodeInvalidRequest)
	}
	return client.check(ctx, user, organization, clientID)
}

func (client *Client) List(ctx context.Context, user string, size int32, token string) ([]Grant, string, error) {
	response, err := client.service.ListProductOrganizations(ctx, connect.NewRequest(&v1.ListProductOrganizationsRequest{Product: client.product, UserId: user, PageSize: size, PageToken: token}))
	if err != nil {
		if connect.CodeOf(err) == connect.CodeInvalidArgument {
			return nil, "", err
		}
		return nil, "", failureOf(err, ErrUnavailable)
	}
	items := make([]Grant, 0, len(response.Msg.Organizations))
	for _, item := range response.Msg.Organizations {
		if !uuidv7.Valid(item.OrganizationId) || !uuidv7.Valid(item.MembershipId) || !item.CreateTime.IsValid() || (item.Role != v1.ProductRole_PRODUCT_ROLE_MEMBER && item.Role != v1.ProductRole_PRODUCT_ROLE_ADMIN) {
			return nil, "", newFailure(ErrUnavailable, CodeInvalidResponse)
		}
		items = append(items, Grant{OrganizationID: item.OrganizationId, MembershipID: item.MembershipId, Role: item.Role, Name: item.Name, Created: item.CreateTime.AsTime(), Owner: item.Owner})
	}
	return items, response.Msg.NextPageToken, nil
}

func (client *Client) check(ctx context.Context, user, organization, delegatingClient string) (Grant, error) {
	response, err := client.service.CheckProductAccess(ctx, connect.NewRequest(&v1.CheckProductAccessRequest{
		Product: client.product, OrganizationId: organization, UserId: user, DelegatingClientId: delegatingClient,
	}))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return Grant{}, newFailure(ErrDenied, accountsCode(err))
	}
	if err != nil {
		return Grant{}, failureOf(err, ErrUnavailable)
	}
	grant := response.Msg
	if _, err := uuidv7.Parse(grant.MembershipId); err != nil || (grant.Role != v1.ProductRole_PRODUCT_ROLE_MEMBER && grant.Role != v1.ProductRole_PRODUCT_ROLE_ADMIN) {
		return Grant{}, newFailure(ErrUnavailable, CodeInvalidResponse)
	}
	if delegatingClient != "" && (grant.Role != v1.ProductRole_PRODUCT_ROLE_MEMBER || grant.Owner) {
		return Grant{}, newFailure(ErrDenied, Code(connect.CodePermissionDenied.String()))
	}
	return Grant{OrganizationID: organization, MembershipID: grant.MembershipId, Role: grant.Role, Name: grant.Name, Created: grant.CreateTime.AsTime(), Owner: grant.Owner}, nil
}

func (client *Client) Activate(ctx context.Context, organization, membership string) error {
	response, err := client.service.RecordProductActivation(ctx, connect.NewRequest(&v1.RecordProductActivationRequest{
		Product: client.product, OrganizationId: organization, MembershipId: membership,
	}))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return newFailure(ErrDenied, accountsCode(err))
	}
	if err != nil {
		return failureOf(err, ErrUnavailable)
	}
	if response.Msg.GetActivation().GetProduct() != client.product || !response.Msg.Activation.GetActivateTime().IsValid() {
		return newFailure(ErrUnavailable, CodeInvalidResponse)
	}
	return nil
}

// CheckService verifies machine-only access without creating a user grant.
// The receiving server must authenticate clientID before calling this method.
// Only not_found denies the organization. permission_denied describes the
// calling service's own authorization or mapping, so it is unavailable.
func (client *Client) CheckService(ctx context.Context, organization, clientID string) error {
	if client.product != v1.Product_PRODUCT_OWNSAND || clientID == "" {
		return newFailure(ErrDenied, CodeInvalidRequest)
	}
	response, err := client.service.CheckProductAccess(ctx, connect.NewRequest(&v1.CheckProductAccessRequest{
		Product: client.product, OrganizationId: organization, DelegatingClientId: clientID,
	}))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return newFailure(ErrDenied, accountsCode(err))
	}
	if err != nil {
		return failureOf(err, ErrUnavailable)
	}
	if !response.Msg.CreateTime.IsValid() || response.Msg.MembershipId != "" || response.Msg.Owner || response.Msg.Role != 0 {
		return newFailure(ErrUnavailable, CodeInvalidResponse)
	}
	return nil
}
