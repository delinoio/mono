// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"log/slog"
	"os"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/consolefixture"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun/sandrunfake"
)

func main() {
	sandrun, closeServer := sandrunfake.Start()
	defer closeServer()
	env := map[string]string{"ACCOUNTS_API_URL": sandrun.URL, "SANDRUN_API_ORIGIN": sandrun.URL, "MACHINE_TOKEN": sandrunfake.Token}
	err := consolefixture.Serve(env, func(id, user string) map[string]string {
		sandrun.SetMember(id, user, sandrunv1.Role_ROLE_OWNER)
		return map[string]string{"organizationId": id}
	})
	if err != nil {
		slog.Error("SandRun fixture failed", "error", err)
		os.Exit(1)
	}
}
