// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv_test

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestFailProgramExitCommitsCanBeReenabled(t *testing.T) {
	env := testenv.New(t)
	assertFixtureInstalled := func(cycle int, installed bool) {
		t.Helper()
		var functionExists, triggerExists bool
		err := env.DB.Pool.QueryRow(t.Context(), `
			SELECT to_regprocedure('fail_program_exit()') IS NOT NULL,
			       EXISTS (
			           SELECT 1 FROM pg_trigger
			           WHERE tgrelid = 'runners'::regclass AND tgname = 'fail_program_exit'
			       )`).Scan(&functionExists, &triggerExists)
		if err != nil {
			t.Fatalf("cycle %d: query fixture objects: %v", cycle, err)
		}
		if functionExists != installed || triggerExists != installed {
			t.Fatalf("cycle %d: function exists = %t, trigger exists = %t, want both = %t",
				cycle, functionExists, triggerExists, installed)
		}
	}

	for cycle := 1; cycle <= 2; cycle++ {
		restore := env.FailProgramExitCommits()
		assertFixtureInstalled(cycle, true)
		restore()
		assertFixtureInstalled(cycle, false)
	}
}

// recordingTB stands in for a subtest's testing.TB: Fatalf records the failure
// and stops the calling goroutine like FailNow does.
type recordingTB struct {
	testing.TB
	failure string
}

func (r *recordingTB) Helper() {}

func (r *recordingTB) Fatalf(format string, args ...any) {
	r.failure = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func TestWithTReportsSetupFailureOnCaller(t *testing.T) {
	env := testenv.New(t)
	// Make every setup RPC fail while the database and the cleanup stay intact.
	env.Server.Close()

	child := &recordingTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		env.WithT(child).NewOrg("alice")
		t.Error("NewOrg returned after a failed RPC")
	}()
	<-done

	if !strings.HasPrefix(child.failure, "create organization:") {
		t.Fatalf("failure reported on the caller = %q, want a create organization failure", child.failure)
	}
	if t.Failed() {
		t.Fatal("the setup failure also failed the test that owns the environment")
	}
}

func TestWithTSharesEnvironmentOwnership(t *testing.T) {
	env := testenv.New(t)
	view := env.WithT(t)
	if view == env {
		t.Fatal("WithT returned the same Env, want a copy")
	}
	if env.T != testing.TB(t) {
		t.Fatal("WithT changed the owner's T")
	}
	if view.Server != env.Server || view.DB != env.DB {
		t.Fatal("the view does not share the server and database of the environment")
	}
}
