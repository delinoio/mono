// SPDX-License-Identifier: FSL-1.1-ALv2

package ownsandclient_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

// TestTemplateConfirmedMissingClassifiesLookupErrors checks which lookup
// errors prove that a template is missing. A not_found code is not enough: the
// Connect client also derives it from the plain HTTP 404 of an intermediary.
func TestTemplateConfirmedMissingClassifiesLookupErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil},
		{name: "wire not_found", err: connect.NewWireError(connect.CodeNotFound, errors.New("template not found")), want: true},
		{name: "complete list without match", err: connect.NewError(connect.CodeNotFound, ownsandclient.ErrTemplateNotFound), want: true},
		{name: "plain not_found", err: connect.NewError(connect.CodeNotFound, errors.New("404 Not Found"))},
		{name: "wire unavailable", err: connect.NewWireError(connect.CodeUnavailable, errors.New("busy"))},
		{name: "wire internal with sentinel", err: connect.NewWireError(connect.CodeInternal, ownsandclient.ErrTemplateNotFound)},
		{name: "not a connect error", err: errors.New("boom")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ownsandclient.TemplateConfirmedMissing(tc.err); got != tc.want {
				t.Fatalf("TemplateConfirmedMissing(%v) = %t, want %t", tc.err, got, tc.want)
			}
		})
	}
}

// TestSDKTemplateGuestOSAbsenceOverHTTP runs the SDK adapter against a local
// OwnSand server. It covers a plain HTTP 404 from an intermediary, a not_found
// answer of OwnSand, a template that is absent from a complete list and valid
// templates of each guest OS.
func TestSDKTemplateGuestOSAbsenceOverHTTP(t *testing.T) {
	t.Parallel()
	const templateID = "target-template"
	listed := func(ids ...string) func(context.Context) (*ownsandv1.ListTemplatesResponse, error) {
		return func(context.Context) (*ownsandv1.ListTemplatesResponse, error) {
			res := &ownsandv1.ListTemplatesResponse{}
			for _, id := range ids {
				res.Templates = append(res.Templates, &ownsandv1.Template{TemplateId: id, SnapshotId: "snapshot-" + id})
			}
			return res, nil
		}
	}
	for _, tc := range []struct {
		name string
		// plain404 makes the server answer ListTemplates with a plain HTTP 404.
		plain404 bool
		list     func(context.Context) (*ownsandv1.ListTemplatesResponse, error)
		guest    ownsandv1.GuestOs
		// snapshotErr is the GetSnapshot error, or nil to return guest.
		snapshotErr error
		wantGuest   ownsandv1.GuestOs
		wantCode    connect.Code
		wantMissing bool
	}{
		// connect-go reads the HTTP 404 of an intermediary, which has no Connect
		// error body, as unimplemented. It is not a confirmed absence either way.
		{name: "plain 404 on list", plain404: true, wantCode: connect.CodeUnimplemented},
		{
			name: "wire not_found on list",
			list: func(context.Context) (*ownsandv1.ListTemplatesResponse, error) {
				return nil, connect.NewError(connect.CodeNotFound, errors.New("template not found"))
			},
			wantCode: connect.CodeNotFound, wantMissing: true,
		},
		{name: "absent from complete list", list: listed("other-template"), wantCode: connect.CodeNotFound, wantMissing: true},
		{
			name: "wire not_found on snapshot", list: listed(templateID),
			snapshotErr: connect.NewError(connect.CodeNotFound, errors.New("snapshot not found")),
			wantCode:    connect.CodeNotFound, wantMissing: true,
		},
		{name: "valid linux", list: listed(templateID), guest: ownsandv1.GuestOs_GUEST_OS_LINUX, wantGuest: ownsandv1.GuestOs_GUEST_OS_LINUX},
		{name: "valid macos", list: listed(templateID), guest: ownsandv1.GuestOs_GUEST_OS_MACOS, wantGuest: ownsandv1.GuestOs_GUEST_OS_MACOS},
		{name: "valid windows", list: listed(templateID), guest: ownsandv1.GuestOs_GUEST_OS_WINDOWS, wantGuest: ownsandv1.GuestOs_GUEST_OS_WINDOWS},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			listProcedure := ownsandv1connect.SnapshotServiceListTemplatesProcedure
			if tc.plain404 {
				// Not a Connect answer: an intermediary without the route.
				mux.HandleFunc(listProcedure, http.NotFound)
			} else {
				mux.Handle(listProcedure, connect.NewUnaryHandler(listProcedure,
					func(ctx context.Context, _ *connect.Request[ownsandv1.ListTemplatesRequest]) (*connect.Response[ownsandv1.ListTemplatesResponse], error) {
						res, err := tc.list(ctx)
						if err != nil {
							return nil, err
						}
						return connect.NewResponse(res), nil
					}))
			}
			getProcedure := ownsandv1connect.SnapshotServiceGetSnapshotProcedure
			mux.Handle(getProcedure, connect.NewUnaryHandler(getProcedure,
				func(context.Context, *connect.Request[ownsandv1.GetSnapshotRequest]) (*connect.Response[ownsandv1.GetSnapshotResponse], error) {
					if tc.snapshotErr != nil {
						return nil, tc.snapshotErr
					}
					return connect.NewResponse(&ownsandv1.GetSnapshotResponse{Snapshot: &ownsandv1.Snapshot{GuestOs: tc.guest}}), nil
				}))
			server := httptest.NewUnstartedServer(mux)
			server.Config.Protocols = new(http.Protocols)
			server.Config.Protocols.SetUnencryptedHTTP2(true)
			server.Start()
			t.Cleanup(server.Close)

			client, err := (ownsandclient.SDKFactory{BaseURL: server.URL}).New("ownsand-org", "osk_"+strings.Repeat("a", 43))
			if err != nil {
				t.Fatal(err)
			}
			guest, err := client.TemplateGuestOS(t.Context(), templateID)
			if tc.wantCode == 0 {
				if err != nil || guest != tc.wantGuest {
					t.Fatalf("TemplateGuestOS = (%s, %v), want (%s, nil)", guest, err, tc.wantGuest)
				}
				return
			}
			if connect.CodeOf(err) != tc.wantCode {
				t.Fatalf("TemplateGuestOS error = %v, want code %s", err, tc.wantCode)
			}
			if got := ownsandclient.TemplateConfirmedMissing(err); got != tc.wantMissing {
				t.Fatalf("TemplateConfirmedMissing(%v) = %t, want %t", err, got, tc.wantMissing)
			}
		})
	}
}
