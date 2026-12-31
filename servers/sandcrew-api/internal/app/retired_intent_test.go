// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun/sandrunfake"
)

// A membership change does not show that SandRun deleted the dev session of a
// creation whose reply was lost. The reconciliation keeps the intent as cleanup
// work until the dev session is deleted, and never adopts it.
func TestReconcileKeepsCleanupOfAttemptedCreation(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	e.fake.After("CreateDevSession", lost)
	fails(t, connect.CodeUnavailable, e.as(carol).CreateSession, e.creation("a private prompt"))
	e.fake.After("CreateDevSession", nil)
	if len(e.fake.Guests()) != 1 || e.count("session_creation_intents") != 1 {
		t.Fatal("the create call did not leave an intent and a dev session")
	}
	e.stop()
	// Only the membership check says that carol left. SandRun still serves the
	// user, as it does after an Accounts membership change that it has not seen.
	e.fake.Before("GetMembershipState", func(_ context.Context, c sandrunfake.Call) error {
		if c.User == carol {
			return connect.NewError(connect.CodeNotFound, errors.New("not a member"))
		}
		return nil
	})
	var failDelete atomic.Bool
	failDelete.Store(true)
	e.fake.Before("DeleteDevSession", func(context.Context, sandrunfake.Call) error {
		if failDelete.Load() {
			return connect.NewError(connect.CodeUnavailable, errors.New("down"))
		}
		return nil
	})
	// The intent is not settled yet, so the first recovery run leaves it alone
	// and only the reconciliation retires it. A settled intent would let the
	// recovery adopt the dev session before the reconciliation runs.
	reconciling(e)
	e.start()
	e.eventually("the retired intent", func() bool {
		return scalar[int](e, `SELECT count(*) FROM session_creation_intents WHERE retired AND octet_length(first_input)=1`) == 1
	})
	e.stop()
	e.settle()
	e.start()
	e.eventually("a failed cleanup", func() bool { return len(e.fake.Calls("DeleteDevSession")) > 0 })
	if e.count("session_creation_intents") != 1 || e.fake.Guests()[0].State() == sandrunv1.RequestState_REQUEST_STATE_ENDED {
		t.Fatal("a failed deletion dropped the cleanup record")
	}
	if e.count("sessions") != 0 {
		t.Fatal("the retired intent was adopted")
	}

	// The next run deletes the dev session and then the record.
	e.stop()
	failDelete.Store(false)
	e.start()
	e.eventually("the cleanup", func() bool { return e.count("session_creation_intents") == 0 })
	if got := e.fake.Guests()[0].State(); got != sandrunv1.RequestState_REQUEST_STATE_ENDED {
		t.Fatalf("dev session state %v, want ended", got)
	}
	if e.count("sessions") != 0 || e.metric("session_creation_recoveries", "CLEANED_UP") != 1 {
		t.Fatal("the cleanup result")
	}
}

// With an unchanged membership, the recovery still adopts the dev session.
func TestRecoveryAdoptsAttemptedCreationOfCurrentMembership(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	e.fake.After("CreateDevSession", lost)
	fails(t, connect.CodeUnavailable, e.as(carol).CreateSession, e.creation("hello"))
	e.fake.After("CreateDevSession", nil)
	e.stop()
	e.settle()
	reconciling(e)
	e.start()
	e.eventually("the adoption", func() bool { return e.count("sessions") == 1 && e.count("session_creation_intents") == 0 })
	if len(e.fake.Calls("DeleteDevSession")) != 0 {
		t.Fatal("an adopted dev session was deleted")
	}
}
