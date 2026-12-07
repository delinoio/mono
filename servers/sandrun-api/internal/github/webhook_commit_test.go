// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// TestWebhookUncertainCommit loses or prevents the COMMIT of a workflow_job
// delivery and checks the answer, the stored state and the follow-up work
// (the dispatcher kick) against what PostgreSQL stored, so a delivery whose
// COMMIT reply was lost is not left as a "failed" delivery that its redelivery
// would then skip as a duplicate.
func TestWebhookUncertainCommit(t *testing.T) {
	t.Parallel()
	const marker = "github-webhook-commit-fault"
	for _, tc := range []struct {
		name string
		mode dbtest.CommitFaultMode
		// wantStatus is the answer to the delivery with the fault.
		wantStatus int
		// durable is whether the delivery ID and the request are stored.
		durable bool
	}{
		{name: "lost commit reply is a processed delivery", mode: dbtest.CommitFaultLoseReply, wantStatus: http.StatusNoContent, durable: true},
		{name: "connection lost before commit stays replayable", mode: dbtest.CommitFaultDropBeforeCommit, wantStatus: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fault := dbtest.NewCommitFault(marker)
			// kicks counts the dispatcher kicks, the follow-up work of a
			// created request. manualDispatch keeps the other kick sources
			// (the surplus worker) from running.
			var kicks atomic.Int32
			countKicks := func(o *app.Options) {
				o.Extensions = append(o.Extensions, func(r *app.Registry) error {
					kick := r.Service.OnWorkChange
					r.Service.OnWorkChange = func(orgID string) {
						kicks.Add(1)
						if kick != nil {
							kick(orgID)
						}
					}
					return nil
				})
			}
			w := newGHWorld(t, worldOpts{manualDispatch: true}, testenv.WithCommitFault(t, fault), countKicks)
			ctx := t.Context()
			w.link(t, 501, "acme")
			w.createProfile(t, ghProfile("linux", 0))
			// The notice marks the transaction that records a delivery ID.
			for _, stmt := range []string{
				`CREATE FUNCTION announce_webhook_delivery() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE NOTICE '` + marker + `'; RETURN NEW; END $$`,
				`CREATE TRIGGER announce_webhook_delivery AFTER INSERT ON webhook_deliveries FOR EACH ROW EXECUTE FUNCTION announce_webhook_delivery()`,
			} {
				if _, err := w.env.DB.Pool.Exec(ctx, stmt); err != nil {
					t.Fatal(err)
				}
			}

			body, err := json.Marshal(job("queued", 501, 9001, sandRunLinux, ""))
			if err != nil {
				t.Fatal(err)
			}
			const guid = "commit-fault-delivery"
			deliver := func() int {
				return w.gh.SendRaw(w.gh.Headers("workflow_job", guid, body), body)
			}
			recorded := func() int {
				var n int
				if err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM webhook_deliveries WHERE delivery_id = $1", guid).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			requests := func() int { return len(w.requests(t)) }
			base := kicks.Load()
			kicked := func() int32 { return kicks.Load() - base }

			fault.Arm(tc.mode)
			if got := deliver(); got != tc.wantStatus {
				t.Fatalf("delivery with the COMMIT fault: status %d, want %d", got, tc.wantStatus)
			}
			if fault.Fired() != 1 {
				t.Fatalf("faults fired = %d, want 1", fault.Fired())
			}
			if tc.durable {
				if recorded() != 1 || requests() != 1 {
					t.Fatalf("after the lost reply: %d delivery IDs and %d requests stored, want 1 and 1", recorded(), requests())
				}
				// The follow-up work runs once, after the answer.
				eventually(t, "the dispatcher kick of the committed delivery", func() bool { return kicked() == 1 })
				if req := w.requestOfJob(t, 9001); req == nil || req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
					t.Fatalf("request %v, want QUEUED", req)
				}
				// The redelivery is a duplicate: it changes nothing and runs
				// no follow-up work again.
				if got := deliver(); got != http.StatusNoContent {
					t.Fatalf("redelivery: status %d, want %d", got, http.StatusNoContent)
				}
				stays(t, "the kicks after the duplicate redelivery", func() bool { return kicked() == 1 && requests() == 1 && recorded() == 1 })
				return
			}
			// The server aborted the transaction: nothing is stored, no
			// follow-up work runs, and the redelivery is processed.
			if recorded() != 0 || requests() != 0 {
				t.Fatalf("after the dropped COMMIT: %d delivery IDs and %d requests stored, want 0 and 0", recorded(), requests())
			}
			stays(t, "the kicks after the rolled back delivery", func() bool { return kicked() == 0 })
			if got := deliver(); got != http.StatusNoContent {
				t.Fatalf("redelivery: status %d, want %d", got, http.StatusNoContent)
			}
			if recorded() != 1 || requests() != 1 {
				t.Fatalf("after the redelivery: %d delivery IDs and %d requests stored, want 1 and 1", recorded(), requests())
			}
			eventually(t, "the dispatcher kick of the redelivery", func() bool { return kicked() == 1 })
		})
	}
}
