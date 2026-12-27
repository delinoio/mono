// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"log/slog"
	"os"
	"strings"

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
	err := consolefixture.Serve(env, func(id, user string) map[string]string {
		name := "Billing " + id
		accounts.AddAccount(id, name, map[string]accountsv1.BillingAccountRole{user: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
		return map[string]string{"billingAccountId": id, "billingAccountName": name}
	})
	if err != nil {
		slog.Error("accounts fixture failed", "error", err)
		os.Exit(1)
	}
}
