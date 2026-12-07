// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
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
	// The environment is built by hand with inert, non-nil pointers so that
	// the test needs no database and WithT is the only code under test.
	server := &httptest.Server{}
	database := &db.DB{}
	env := &testenv.Env{T: t, Server: server, DB: database}

	// The subtest handle differs from the owner's handle, so a WithT that
	// writes the owner's T instead of the copy's T fails.
	t.Run("child", func(child *testing.T) {
		view := env.WithT(child)
		if view == env {
			child.Fatal("WithT returned the same Env, want a copy")
		}
		if env.T != testing.TB(t) {
			child.Fatal("WithT changed the owner's T")
		}
		if view.T != testing.TB(child) {
			child.Fatal("the view does not report on the T passed to WithT")
		}
		if view.Server == nil || view.Server != env.Server || view.DB == nil || view.DB != env.DB {
			child.Fatal("the view does not share the server and database of the environment")
		}
	})
}

// stallingTB records Fatalf and ends the calling goroutine like the real one.
type stallingTB struct {
	testing.TB
	ctx    context.Context
	failed chan string
}

func (s *stallingTB) Context() context.Context { return s.ctx }
func (s *stallingTB) Helper()                  {}
func (s *stallingTB) Fatalf(format string, args ...any) {
	s.failed <- fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// runStalled runs fn against an Env whose control plane never answers and
// returns the Fatalf message and how long fn took.
func runStalled(t *testing.T, ctx context.Context, fn func(env *testenv.Env)) (string, time.Duration) {
	t.Helper()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		<-release
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	tb := &stallingTB{TB: t, ctx: ctx, failed: make(chan string, 1)}
	env := &testenv.Env{T: tb, Server: srv}
	start := time.Now()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(env)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("fixture helper did not return")
	}
	select {
	case msg := <-tb.failed:
		return msg, time.Since(start)
	default:
		t.Fatal("fixture helper returned without Fatalf")
		return "", 0
	}
}

func TestFixtureHelpersFailWithinBoundOnStalledRPC(t *testing.T) {
	t.Cleanup(testenv.SetFixtureRPCTimeout(200 * time.Millisecond))
	cases := map[string]func(env *testenv.Env){
		"NewOrg":    func(env *testenv.Env) { env.NewOrg("alice") },
		"Join":      func(env *testenv.Env) { env.Join("org", "alice", "bob", sandrunv1.Role_ROLE_MEMBER) },
		"NewAPIKey": func(env *testenv.Env) { env.NewAPIKey("org", "alice") },
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			msg, took := runStalled(t, t.Context(), fn)
			if took > 5*time.Second {
				t.Fatalf("helper took %v, want it bounded near the fixture timeout", took)
			}
			if !strings.Contains(msg, "deadline exceeded") {
				t.Fatalf("Fatalf message = %q, want a deadline error", msg)
			}
		})
	}
}

func TestFixtureContextHelpersHonorShorterCallerDeadline(t *testing.T) {
	t.Cleanup(testenv.SetFixtureRPCTimeout(time.Minute))
	// Only the explicit caller context carries the 100ms deadline. The fake
	// test context stays deadline-free, so a helper that falls back to
	// e.T.Context() would wait for the one-minute fixture timeout and fail the
	// elapsed guard below.
	callerCtx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	msg, took := runStalled(t, t.Context(), func(env *testenv.Env) {
		env.JoinContext(callerCtx, "org", "alice", "bob", sandrunv1.Role_ROLE_MEMBER)
	})
	if took > 5*time.Second {
		t.Fatalf("helper took %v, caller deadline of 100ms was ignored", took)
	}
	if !strings.Contains(msg, "deadline exceeded") {
		t.Fatalf("Fatalf message = %q, want a deadline error", msg)
	}
}
