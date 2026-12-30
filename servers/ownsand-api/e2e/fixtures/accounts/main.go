// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/internal/consolefixture"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
)

func main() {
	accounts, closeServer := accountstest.Start(nil)
	defer closeServer()
	env := map[string]string{}
	for _, entry := range accounts.Env() {
		key, value, _ := strings.Cut(entry, "=")
		env[key] = value
	}
	// Scope each loopback control to the two organizations of its fixture user.
	mux := http.NewServeMux()
	control := httptest.NewServer(mux)
	defer control.Close()
	client := accounts.Client()
	err := consolefixture.Serve(env, func(id, user string) map[string]string {
		name := "Billing " + id
		accounts.AddAccount(id, name, map[string]accountsv1.BillingAccountRole{user: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
		org := accounts.Directory.Grant(user, "Contoso", accountsv1.ProductRole_PRODUCT_ROLE_ADMIN, true)
		other := accounts.Directory.Grant(user, "Fabrikam", accountsv1.ProductRole_PRODUCT_ROLE_ADMIN, true)
		const service = accountsv1.ServiceId_SERVICE_ID_OWNSAND
		link := func(ctx context.Context, orgID, orgName string) error {
			_, err := client.LinkOrganization(ctx, connect.NewRequest(&accountsv1.LinkOrganizationRequest{Service: service, OrganizationId: orgID, OrganizationName: orgName, UserId: user, BillingAccountId: id}))
			return err
		}
		if err := link(context.Background(), org, "Contoso"); err != nil {
			panic(err)
		}
		path := "/billing/" + other
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			if err := link(r.Context(), other, "Fabrikam"); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
		})
		mux.HandleFunc("DELETE "+path, func(w http.ResponseWriter, r *http.Request) {
			if _, err := client.UnlinkOrganization(r.Context(), connect.NewRequest(&accountsv1.UnlinkOrganizationRequest{Service: service, OrganizationId: other})); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
		})
		accounts.Directory.Grant(user, "Northwind", accountsv1.ProductRole_PRODUCT_ROLE_MEMBER, false)
		return map[string]string{"billingControl": control.URL + path, "organizationId": org, "billingAccountId": id, "billingAccountName": name}
	})
	if err != nil {
		slog.Error("accounts fixture failed", "error", err)
		os.Exit(1)
	}
}
