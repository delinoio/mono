// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestRegistrationCleanupRetriesTokenErrors(t *testing.T) {
	t.Parallel()
	for _, cleanup := range []string{"normal", "surplus"} {
		for _, status := range []int{http.StatusNotFound, http.StatusUnprocessableEntity} {
			t.Run(cleanup+"/"+http.StatusText(status), func(t *testing.T) {
				w := newGHWorld(t, worldOpts{manualDispatch: true})
				runnerID, stopDrivers := prepareWaitingRunner(t, w)
				stopDrivers()
				runner := w.runner(t, runnerID)
				reg, found := w.gh.RunnerByName("sandrun-" + runnerID)
				if !found {
					t.Fatal("waiting runner has no GitHub registration")
				}

				var sandboxDeletes atomic.Int32
				handler := connect.NewUnaryHandler(ownsandv1connect.SandboxServiceDeleteSandboxProcedure,
					func(_ context.Context, req *connect.Request[ownsandv1.DeleteSandboxRequest]) (*connect.Response[ownsandv1.DeleteSandboxResponse], error) {
						if req.Msg.GetSandboxId() != runner.GetOwnsandSandboxId() {
							t.Errorf("unexpected sandbox ID %q", req.Msg.GetSandboxId())
						}
						sandboxDeletes.Add(1)
						return connect.NewResponse(&ownsandv1.DeleteSandboxResponse{
							Sandbox: &ownsandv1.Sandbox{State: ownsandv1.SandboxState_SANDBOX_STATE_DELETED},
						}), nil
					})
				ownSand := httptest.NewUnstartedServer(handler)
				ownSand.Config.Protocols = new(http.Protocols)
				ownSand.Config.Protocols.SetUnencryptedHTTP2(true)
				ownSand.Start()
				t.Cleanup(ownSand.Close)

				// Use a fresh client so cleanup must request a token.
				w.gh.Update(func() { w.gh.FailInstallationToken = status })
				tokenCalls := w.gh.Calls("create_installation_token")
				replicaLayers := &layers.Layers{}
				replica := w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{
					OwnSand: ownsandclient.SDKFactory{BaseURL: ownSand.URL},
					GitHub:  w.githubOptions(w.env.Clock.Now),
				}, replicaLayers))

				wantPendingState := sandrunv1.RunnerState_RUNNER_STATE_DELETING
				if cleanup == "surplus" {
					w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
					replicaLayers.GitHub.CheckSurplusOnce(t.Context())
					assertSurplusClaim(t, w, runnerID)
					wantPendingState = sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
				} else {
					_, err := replica.User(w.org.Admin).Work.DeleteRunner(t.Context(), connect.NewRequest(&sandrunv1.DeleteRunnerRequest{
						OrganizationId: w.org.ID, RunnerId: runnerID,
					}))
					if err != nil {
						t.Fatal(err)
					}
				}
				registrationRemoved := func() bool {
					var removed bool
					if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT registration_removed FROM github_runners WHERE runner_id = $1", runnerID).Scan(&removed); err != nil {
						t.Fatal(err)
					}
					return removed
				}
				if state := w.runner(t, runnerID).GetState(); state != wantPendingState || registrationRemoved() ||
					w.gh.Calls("create_installation_token") != tokenCalls+1 || w.gh.Calls("delete_runner") != 0 || sandboxDeletes.Load() != 0 {
					t.Fatalf("token failure did not retain pending cleanup: runner state %v, GitHub DELETE calls %d, OwnSand DELETE calls %d",
						state, w.gh.Calls("delete_runner"), sandboxDeletes.Load())
				}

				w.gh.Update(func() { w.gh.FailInstallationToken = 0 })
				if cleanup == "surplus" {
					eventually(t, "surplus retry", func() bool {
						replicaLayers.GitHub.CheckSurplusOnce(t.Context())
						return pendingSurplusGeneration(t, w) == ""
					})
				} else if status == http.StatusNotFound {
					// GitHub can remove the registration before SandRun retries.
					w.gh.ForgetRunner(reg.ID)
				}
				replicaLayers.Engine.DeleteSandboxOf(t.Context(), w.org.ID, runnerID)
				if cleanup == "normal" && status == http.StatusNotFound &&
					!strings.Contains(w.ghLogs.String(), `"op":"delete_runner","status":404`) {
					t.Fatal("GitHub did not return 404 from the runner DELETE")
				}
				if state := w.runner(t, runnerID).GetState(); state != sandrunv1.RunnerState_RUNNER_STATE_DELETED ||
					!registrationRemoved() || w.gh.Calls("delete_runner") != 1 || sandboxDeletes.Load() != 1 {
					t.Fatalf("retry did not finish cleanup: runner state %v, GitHub DELETE calls %d, OwnSand DELETE calls %d",
						state, w.gh.Calls("delete_runner"), sandboxDeletes.Load())
				}
			})
		}
	}
}
