// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/dbtesturl"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestSandboxOrderDefaultSharedPool(t *testing.T) {
	t.Parallel()
	database, err := db.Open(t.Context(), sandboxOrderDefaultPoolURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	env := testenv.NewWithDatabase(t, database, func(o *app.Options) {
		o.Timing.CommandWait = 3 * fixtureLockTimeout
	})
	firstOrg, firstSandbox, agent := runningSandboxOnAgent(t, env)
	secondOrg := env.NewOrg("bob")
	secondDevice, _ := setupAgent(t, env, secondOrg, nil)
	secondSandbox := createRunningSandboxOnDevice(t, secondOrg, secondDevice)

	held := holdSlots(agent, 1, func(cmd *ownsandv1.AgentCommand) bool {
		return cmd.GetPauseSandbox().GetSandboxId() == firstSandbox
	})
	defer held.Release()
	firstCtx, cancelFirst := context.WithTimeout(t.Context(), 4*fixtureLockTimeout)
	defer cancelFirst()
	firstDone := make(chan error, 1)
	go func() {
		_, err := pauseRPCWithContext(firstCtx, firstOrg.OwnerClient, firstOrg.ID, firstSandbox)
		firstDone <- err
	}()
	agent.Eventually("first agent withholds the pause result", func() bool { return held.heldCount() == 1 })

	secondCtx, cancelSecond := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancelSecond()
	sandbox, err := pauseRPCWithContext(secondCtx, secondOrg.OwnerClient, secondOrg.ID, secondSandbox)
	if err != nil {
		t.Fatalf("pause in the second organization while the first waits: %v", err)
	}
	if sandbox.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Errorf("second sandbox state = %v, want PAUSED", sandbox.GetState())
	}
	select {
	case err := <-firstDone:
		t.Fatalf("first pause returned while the agent withheld its result: %v", err)
	default:
	}
	held.Release()
	if err := <-firstDone; err != nil {
		t.Fatalf("first pause after its agent replied: %v", err)
	}
	if got, want := database.Pool.Config().MaxConns, int32(max(6, runtime.NumCPU())); got != want {
		t.Errorf("shared pool maximum = %d, want %d", got, want)
	}
}

func TestSandboxOrderPoolStartupWarning(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		directLimit string
		warnings    int
	}{
		{"shared", "", 1},
		{"separate with one caller slot", "2", 1},
		{"separate with two caller slots", "3", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := sandboxOrderDefaultPoolURL(t)
			request := dbtesturl.AppendParams(base, "pool_max_conns=7&pool%5Fmax%5Fconns=4")
			var direct string
			if tc.directLimit != "" {
				direct = dbtesturl.AppendParams(base, "pool_max_conns="+tc.directLimit)
			}
			database, err := db.OpenWithDirect(t.Context(), request, direct)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(database.Close)
			env := testenv.NewWithDatabase(t, database)
			if got := database.Pool.Config().MaxConns; got != 4 {
				t.Errorf("configured request pool maximum = %d, want 4", got)
			}
			const message = `"level":"WARN","msg":"sandbox_order_organization_isolation_unavailable"`
			if got := strings.Count(env.Logs.String(), message); got != tc.warnings {
				t.Errorf("startup isolation warnings = %d, want %d", got, tc.warnings)
			}
		})
	}
}

func sandboxOrderDefaultPoolURL(t *testing.T) string {
	t.Helper()
	// Keep the generated database and session settings. The fixture URL can
	// inherit pool_max_conns from the admin URL, so remove all its spellings.
	base, query, _ := dbtesturl.SplitQuery(dbtest.NewURL(t))
	pairs := slices.DeleteFunc(strings.Split(query, "&"), func(pair string) bool {
		rawKey, _, _ := strings.Cut(pair, "=")
		key, err := url.PathUnescape(strings.Trim(rawKey, " "))
		return err == nil && key == "pool_max_conns"
	})
	return dbtesturl.AppendParams(base, strings.Join(pairs, "&"))
}
