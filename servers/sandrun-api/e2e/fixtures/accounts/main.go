// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	v1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/internal/consolefixture"
)

func main() {
	const token = "fixture-sandrun"
	mux := http.NewServeMux()
	directory := consolefixture.RegisterDirectory(mux, v1.Product_PRODUCT_SANDRUN, token)
	server := httptest.NewServer(mux)
	defer server.Close()
	env := map[string]string{"ACCOUNTS_API_URL": server.URL, "MACHINE_TOKEN": token}
	err := consolefixture.Serve(env, func(_, user string) map[string]string {
		for _, name := range []string{"Contoso", "Fabrikam", "Acme Robotics", "Northwind Labs", strings.Repeat("🧪", 100)} {
			directory.Grant(user, name, v1.ProductRole_PRODUCT_ROLE_ADMIN, true)
		}
		directory.Grant(user, "Globex", v1.ProductRole_PRODUCT_ROLE_ADMIN, false)
		directory.Grant(user, "Northwind", v1.ProductRole_PRODUCT_ROLE_MEMBER, false)
		return map[string]string{}
	})
	if err != nil {
		slog.Error("accounts fixture failed", "error", err)
		os.Exit(1)
	}
}
