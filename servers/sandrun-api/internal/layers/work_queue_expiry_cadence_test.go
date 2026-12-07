// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// TestQueueExpiryIgnoresLongCreateOfOtherOrganization: a dispatcher pass that
// waits in the CreateSandbox call of one organization does not delay the
// expiry of an overdue queued request of another organization. The expiry
// follows within the pass interval, while the create call still runs.
func TestQueueExpiryIgnoresLongCreateOfOtherOrganization(t *testing.T) {
	t.Parallel()
	timing := testenv.FastWorkTiming()
	// The held create call outlasts the whole test, so only the dispatcher
	// pass of the first organization is stuck, not a timed out create.
	timing.CreateTimeout = time.Minute
	a := newWorkWorldWithTiming(t, devsession.Timing{}, &timing)
	waitCreate, resumeCreate := holdCreateSandbox(t, a.fake, 1)
	profileA := a.createProfile(t, devProfileProto("linux-dev", 0, 0))
	sessionA := a.createSession(t, a.env.User(a.org.Member), profileA)
	waitCreate()

	// The second organization has no OwnSand link, so its request stays
	// queued until the maximum queue wait ends it.
	b := &workWorld{world: &world{env: a.env, fake: a.fake, l: a.l, org: a.env.NewOrg("bob")}, osOrg: api.NewID()}
	profileB := b.createProfile(t, devProfileProto("linux-dev", 0, 0))
	sessionB := b.createSession(t, b.env.User(b.org.Member), profileB)
	if got := b.session(t, sessionB.GetDevSessionId()).GetState(); got != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("second organization's session state = %v, want QUEUED", got)
	}
	if _, err := a.env.DB.Pool.Exec(context.Background(), "UPDATE requests SET queue_deadline = $2 WHERE request_id = $1",
		sessionB.GetDevSessionId(), a.env.Clock.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}

	b.waitState(t, sessionB.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
	if got := a.session(t, sessionA.GetDevSessionId()).GetState(); got != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("first organization's session state = %v while its create is held, want QUEUED", got)
	}

	resumeCreate()
	a.waitState(t, sessionA.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
}
